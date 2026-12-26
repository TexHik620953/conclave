package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/harness"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/usage"
)

func TestBenchReportCLI(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "observations.json")
	output := filepath.Join(dir, "report.md")
	raw := `[
 {"scenario":"fix","variant":"A","run":1,"duration_ms":1000,"requests":8,"success":true,"checks_passed":true},
 {"scenario":"fix","variant":"B","run":1,"duration_ms":600,"requests":5,"success":true,"checks_passed":true},
 {"scenario":"fix","variant":"A","run":2,"duration_ms":1000,"requests":8,"success":true,"checks_passed":true},
 {"scenario":"fix","variant":"B","run":2,"duration_ms":600,"requests":5,"success":true,"checks_passed":true}
]`
	if err := os.WriteFile(input, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := benchCmd(dir, []string{"report", "--input", input, "--out", output}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Median active") || !strings.Contains(string(data), "accepted") {
		t.Fatalf("report = %s", data)
	}
}

func TestMetricsExportWorksOffline(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, ".conclave", "conclave.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	u, err := usage.New(st.DB())
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now().UTC().Add(-time.Second)
	if err := u.Add(context.Background(), usage.Record{
		RunID: "run_offline", Provider: "free", Model: "model", Source: "worker",
		StartedAt: start, CreatedAt: start.Add(time.Second), DurationMS: 1000,
		InputTokens: 5, OutputTokens: 2, Requests: 1, Outcome: "ok",
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "metrics.json")
	if err := metricsCmd(dir, []string{"export", "--out", out}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	if !strings.Contains(text, `"unclassified_percent"`) || !strings.Contains(text, `"input_tokens": 5`) {
		t.Fatalf("metrics export = %s", text)
	}
	if strings.Contains(text, "run_offline") {
		t.Fatalf("export not anonymized: %s", text)
	}
}

func TestBenchCollectCLI(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, ".conclave", "conclave.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	run := &domain.Run{
		ID: "run_live", SessionID: "ses_live", Phase: domain.RunCompleted,
		IntegrationVerifyStatus: "passed", CreatedAt: now, UpdatedAt: now.Add(2 * time.Second),
		Usage:  domain.Usage{Requests: 3},
		Ledger: domain.UsageLedger{ByModel: map[string]domain.UsageRecord{"free/model": {Provider: "free", Model: "model", Requests: 3}}},
		Tasks:  []domain.Task{{ID: "T-1", Status: domain.TaskDone, Attempts: 1}},
	}
	if err := st.SaveRun(context.Background(), run); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "observations.json")
	if err := benchCmd(dir, []string{"collect", "--db", dbPath, "--variant", "a", "--scenario", "live", "--out", out}); err != nil {
		t.Fatal(err)
	}
	if err := benchCmd(dir, []string{"collect", "--db", dbPath, "--variant", "B", "--scenario", "live", "--out", out, "--append"}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	observations, err := harness.LoadObservations(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(observations) != 2 {
		t.Fatalf("observations = %#v", observations)
	}
	if observations[0].Variant != "A" || observations[1].Variant != "B" || !observations[0].Success || !observations[0].ChecksPassed || observations[0].Requests != 3 || !observations[0].FirstTryAccepted {
		t.Fatalf("collected = %#v", observations)
	}
}
