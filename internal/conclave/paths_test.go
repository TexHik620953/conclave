package conclave

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func TestResumeRejectsRunPathsOutsideWorkspace(t *testing.T) {
	dir, _ := featureRepo(t)
	oldRoot := t.TempDir()
	run := &domain.Run{
		ID: "run_moved", Phase: domain.RunPaused, Error: "server restarted; resume the run to continue",
		RunDir: filepath.Join(oldRoot, "run"), IntegrationDir: filepath.Join(oldRoot, "run", "integration"),
		Tasks: []domain.Task{{ID: "T-1", Worktree: filepath.Join(oldRoot, "run", "tasks", "T-1-a1")}},
	}
	svc := &Service{cwd: dir, run: run}
	state := svc.Reconcile(context.Background())
	if state.Action != "stop" || state.Code != "stale_paths" || !strings.Contains(state.Reason, "outside the current workspace") {
		t.Fatalf("reconcile stale paths = %+v", state)
	}
	if len(state.AllowedActions) != 1 || state.AllowedActions[0] != "cancel" {
		t.Fatalf("stale paths should not offer resume: %+v", state.AllowedActions)
	}
	if err := svc.Resume(context.Background()); err == nil || !strings.Contains(err.Error(), "outside the current workspace") {
		t.Fatalf("resume stale paths = %v", err)
	}
	if svc.Snapshot().Run.Phase != domain.RunPaused {
		t.Fatalf("failed resume changed phase to %s", svc.Snapshot().Run.Phase)
	}
}

func TestVerifyIntegrationRejectsOutsideWorktree(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	svc := &Service{cwd: dir, cfg: &config.Config{Verification: config.VerificationConfig{Commands: []string{"echo must-not-run"}}},
		run: &domain.Run{ID: "run_outside", IntegrationDir: outside}}
	if err := svc.verifyIntegration(context.Background()); err == nil || !strings.Contains(err.Error(), "outside the current workspace") {
		t.Fatalf("verify outside workspace = %v", err)
	}
}
