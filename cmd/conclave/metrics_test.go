package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/usage"
)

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
