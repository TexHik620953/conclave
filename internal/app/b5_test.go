package app

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

func TestTeamRestartResumesOnceWithoutPost(t *testing.T) {
	ctx := t.Context()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	const yaml = `version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true, reasoning: false, effort: false}
profiles:
  default:
    agent: {model: fake/model, effort: medium}
    master: {model: fake/model, effort: high}
    workers:
      - id: coder
        model: fake/model
        complexity: [1]
        instances: 1
    limits: {max_parallel: 1, max_iterations: 3}
`
	if err := os.WriteFile(global, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, ".conclave", "conclave.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	sess := &domain.Session{ID: "ses_restart", Title: "Team restart", Cwd: dir, Mode: domain.ModeConclave, Model: "fake/model", Effort: "medium", CreatedAt: now, UpdatedAt: now}
	if err := st.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	task, err := tr.Create(ctx, tracker.CreateInput{Title: "ready after restart", Status: tracker.StatusReady, Complexity: 1, Priority: 3, WorkerID: "coder", RunID: "run_restart", BatchID: "run_restart"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		ID: "run_restart", SessionID: sess.ID, Phase: domain.RunRunning, Goal: "restart test", MaxIterations: 3,
		Tasks:     []domain.Task{{ID: task.ID, BoardID: task.ID, Title: task.Title, WorkerID: "coder", Status: domain.TaskPending, Complexity: 1}},
		CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SaveRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	a, err := New(ctx, dir, "")
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	snap := a.Conclave().Snapshot()
	if snap.Run == nil || snap.Run.ID != "run_restart" {
		t.Fatalf("run not loaded: %+v", snap.Run)
	}
	if snap.Run.Phase != domain.RunRunning || snap.Run.Error != "" {
		t.Fatalf("restart did not resume run: phase=%s error=%q", snap.Run.Phase, snap.Run.Error)
	}
	if snap.Running == false {
		t.Fatalf("team watcher did not start: %+v", snap)
	}
	if !a.Queue().Running() {
		t.Fatal("queue did not start on restart recovery")
	}
	// Wait briefly so any duplicate automatic start would be visible.
	time.Sleep(100 * time.Millisecond)
	if !a.Queue().Running() {
		t.Fatal("queue stopped unexpectedly")
	}
	if err := a.Conclave().Pause(); err != nil {
		t.Fatal(err)
	}
	a.PauseQueue()
}
