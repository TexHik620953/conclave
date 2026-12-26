package board

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/usage"
)

type metricsClient struct{ calls int }

func (m *metricsClient) Stream(ctx context.Context, model llm.Model, req llm.Request, sink func(llm.Event) error) error {
	m.calls++
	if m.calls == 1 {
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "w1", Name: "write_file", Arguments: `{"path":"metric.txt","content":"hello"}`}})
	} else {
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	}
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2, Requests: 1, CachedTokens: 3}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRunnerRecordsAttemptToolAndCheckpointMetrics(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	run(t, dir, "config", "user.email", "metrics@example.com")
	run(t, dir, "config", "user.name", "metrics")
	run(t, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "init")
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	u, err := usage.New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {
		BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 10000, MaxOutput: 1000, Capabilities: config.Capabilities{Tools: true}}},
	}}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Effort: "medium", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	r := New(Deps{Config: cfg, Profile: profile, ProfileName: "default", Tracker: tr, Bus: event.New(), Cwd: dir, Usage: u, Client: fakeFactory(&metricsClient{})})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "metric task", Description: "write metric", RunID: "run_metrics", BatchID: "run_metrics", WriteScope: []string{"metric.txt"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusReview, tracker.StatusBlocked, tracker.StatusBacklog)
	if got.Status != tracker.StatusReview {
		t.Fatalf("task status = %s failure=%s", got.Status, got.FailureReason)
	}
	r.Pause()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		runs, err := u.ByRun(ctx)
		if err == nil && len(runs) > 0 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	runs, err := u.ByRun(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].RunID != "run_metrics" {
		t.Fatalf("runs = %#v", runs)
	}
	runAgg := runs[0]
	if runAgg.Requests != 2 || runAgg.InputTokens != 20 || runAgg.OutputTokens != 4 || runAgg.CachedTokens != 6 {
		t.Fatalf("run totals = %#v", runAgg)
	}
	foundAttempt := false
	for _, taskAgg := range runAgg.Tasks {
		if taskAgg.TaskID != task.ID {
			continue
		}
		for _, attempt := range taskAgg.Attempts {
			if attempt.AttemptID != "" && attempt.Model == "fake/m" && attempt.Effort == "medium" && attempt.Outcome == "review" && attempt.ProfileVersion != "" {
				foundAttempt = true
			}
		}
	}
	if !foundAttempt {
		t.Fatalf("attempt metrics = %#v", runAgg.Tasks)
	}
	exported, err := u.AnonymizedExport(ctx)
	if err != nil {
		t.Fatal(err)
	}
	toolFound := false
	for _, tool := range exported.Tools {
		if tool.Name == "write_file" && tool.Calls == 1 && tool.InputBytes > 0 && tool.OutputBytes > 0 {
			toolFound = true
		}
	}
	if !toolFound {
		t.Fatalf("tool metrics = %#v", exported.Tools)
	}
}
