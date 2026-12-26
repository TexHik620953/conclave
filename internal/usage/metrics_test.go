package usage

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/store"
)

func TestByRunRestoresParallelAttemptsPauseAndAllRequests(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	base := time.Date(2026, 3, 4, 5, 0, 0, 0, time.UTC)
	if _, err := st.DB().ExecContext(ctx, `INSERT INTO runs(id,session_id,phase,data,created_at,updated_at) VALUES(?,?,?,?,?,?)`,
		"run_demo", "ses_demo", "completed", "{}", base.Format(time.RFC3339Nano), base.Add(8*time.Second).Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	addRun := func(task, attempt string, step int, started time.Time, duration time.Duration, input, output, cached, reasoning int, reason string) {
		t.Helper()
		startedAt := started
		rec := Record{
			RunID: "run_demo", Pool: "pool-1", SessionID: "ses_demo", TaskID: task, AttemptID: attempt,
			Provider: "free", Model: "model", Source: "worker", AgentID: "agent-" + task, Step: step,
			RequestID: "req-" + task + string(rune('0'+step)), Effort: "medium", Profile: "default", ProfileVersion: "v1",
			StartedAt: startedAt, DurationMS: duration.Milliseconds(), FirstTokenMS: (duration / 4).Milliseconds(),
			Outcome: "ok", RetryReason: reason, InputTokens: input, OutputTokens: output,
			CachedTokens: cached, ReasoningTokens: reasoning, Requests: 1, CreatedAt: started.Add(duration),
		}
		if err := u.Add(ctx, rec); err != nil {
			t.Fatal(err)
		}
	}
	// Two parallel attempts overlap for two seconds.
	addRun("T-1", "att_a", 0, base, time.Second, 100, 20, 10, 2, "")
	addRun("T-2", "att_b", 0, base, 2*time.Second, 200, 40, 30, 4, "")
	// One review retry request.
	addRun("", "att_review", 0, base.Add(5*time.Second), time.Second, 50, 5, 0, 0, "output_limit")

	for _, sp := range []domain.MetricSpan{
		{Kind: "attempt", Name: "worker", RunID: "run_demo", TaskID: "T-1", AttemptID: "att_a", AgentID: "agent-a", Model: "free/model", Effort: "medium", StartedAt: base, EndedAt: base.Add(time.Second), DurationMS: 1000, Outcome: "review"},
		{Kind: "attempt", Name: "worker", RunID: "run_demo", TaskID: "T-2", AttemptID: "att_b", AgentID: "agent-b", Model: "free/model", Effort: "medium", StartedAt: base, EndedAt: base.Add(2 * time.Second), DurationMS: 2000, Outcome: "review"},
		{Kind: "interval", Name: "paused", RunID: "run_demo", Reason: "user_pause", StartedAt: base.Add(2 * time.Second), EndedAt: base.Add(5 * time.Second), DurationMS: 3000},
		{Kind: "interval", Name: "review", RunID: "run_demo", StartedAt: base.Add(5 * time.Second), EndedAt: base.Add(7 * time.Second), DurationMS: 2000, Outcome: "ok", Reason: "output_limit"},
		{Kind: "interval", Name: "waiting_slot", RunID: "run_demo", StartedAt: base.Add(7 * time.Second), EndedAt: base.Add(7500 * time.Millisecond), DurationMS: 500},
	} {
		if err := u.AddSpan(ctx, sp); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := u.ByRun(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 {
		t.Fatalf("runs = %#v", runs)
	}
	got := runs[0]
	if got.RunID != "run_demo" || got.Phase != "completed" || got.Requests != 3 || got.InputTokens != 350 || got.OutputTokens != 65 || got.CachedTokens != 40 || got.ReasoningTokens != 6 {
		t.Fatalf("run totals = %#v", got)
	}
	if got.CalendarMS != 8000 || got.WorkerMS != 3000 || got.UnionActiveMS != 2000 || got.PausedMS != 3000 || got.WaitMS != 500 {
		t.Fatalf("run timing = calendar %d worker %d union %d paused %d wait %d", got.CalendarMS, got.WorkerMS, got.UnionActiveMS, got.PausedMS, got.WaitMS)
	}
	if got.UnclassifiedMS != 500 || got.UnclassifiedPercent != 6.3 {
		t.Fatalf("unclassified = %d ms / %.1f%%", got.UnclassifiedMS, got.UnclassifiedPercent)
	}
	if got.Retries != 1 {
		t.Fatalf("retries = %d, want 1", got.Retries)
	}
	if len(got.Tasks) != 3 {
		t.Fatalf("tasks = %#v", got.Tasks)
	}
	foundRetry := false
	for _, task := range got.Tasks {
		for _, attempt := range task.Attempts {
			if attempt.AttemptID == "att_review" && attempt.RetryReason == "output_limit" && attempt.Requests == 1 {
				foundRetry = true
			}
		}
	}
	if !foundRetry {
		t.Fatalf("review retry was not restored: %#v", got.Tasks)
	}
}

func TestAnonymizedExportWorksWithoutModelServerAndHidesContent(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	u, err := New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	base := time.Now().UTC().Add(-time.Minute)
	secretPrompt := "SECRET PROMPT api_key=sk-should-not-leak"
	if err := u.Add(ctx, Record{
		RunID: "run_private", SessionID: "ses_private", TaskID: "T-secret", AttemptID: "att_private",
		Provider: "free", Model: "model", Source: "worker", InputTokens: 10, OutputTokens: 2, Requests: 1,
		DurationMS: 120, StartedAt: base, CreatedAt: base.Add(120 * time.Millisecond), Outcome: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	if err := u.AddSpan(ctx, domain.MetricSpan{
		Kind: "tool", Name: "write_file", RunID: "run_private", TaskID: "T-secret", AttemptID: "att_private",
		StartedAt: base, EndedAt: base.Add(50 * time.Millisecond), DurationMS: 50, SizeBefore: 40, SizeAfter: 20,
		ChangedPaths: []string{"internal/secret_file.go"}, Outcome: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	raw, err := u.ExportJSON(ctx)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if strings.Contains(text, secretPrompt) || strings.Contains(text, "run_private") || strings.Contains(text, "internal/secret_file.go") {
		t.Fatalf("export leaked private content: %s", text)
	}
	var decoded Export
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatal(err)
	}
	if len(decoded.Runs) != 1 || decoded.Totals.InputTokens != 10 || len(decoded.Tools) != 1 || decoded.Tools[0].Name != "write_file" {
		t.Fatalf("export = %#v", decoded)
	}
	if !strings.Contains(text, `"unclassified_percent"`) || !strings.Contains(text, `"input_bytes": 40`) {
		t.Fatalf("export missing metrics: %s", text)
	}
}
