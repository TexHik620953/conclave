package conclave

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestTeamRequiresBoardQueuePath(t *testing.T) {
	svc := New(Deps{SessionID: "ses_single_path", Cwd: t.TempDir()})
	svc.run = &domain.Run{ID: "run_single", Phase: domain.RunApproval}
	svc.pendingPlan = &domain.Plan{Goal: "ship", Tasks: []domain.Task{{ID: "T-1", Title: "work"}}}
	if err := svc.Approve(t.Context()); err == nil || !strings.Contains(err.Error(), "board queue are unavailable") {
		t.Fatalf("Approve without Board/queue = %v", err)
	}
	if svc.Snapshot().Run.Phase != domain.RunFailed {
		t.Fatalf("phase = %s, want failed", svc.Snapshot().Run.Phase)
	}
}

func TestValidatePlanRequiresOrderingAndQA(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{
		"fake": {BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 1000}}},
	}}
	profile := config.Profile{
		Master: config.AgentConfig{Model: "fake/m"},
		Agent:  config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{
			{ID: "researcher", Model: "fake/m", Tools: []string{"read_file"}},
			{ID: "coder", Model: "fake/m", Tools: []string{"read_file", "write_file"}},
			{ID: "verifier", Model: "fake/m", Tools: []string{"read_file", "shell"}},
		},
	}
	svc := &Service{cfg: cfg, profile: profile}
	base := domain.Plan{Goal: "g", Acceptance: []string{"a"}}
	base.Tasks = []domain.Task{
		{ID: "a", Title: "core", Spec: "s", WorkerID: "coder", WriteScope: []string{"pkg/core.go"}},
		{ID: "b", Title: "tests", Spec: "s", WorkerID: "coder", WriteScope: []string{"pkg/core_test.go"}},
	}
	if err := svc.validatePlan(&base); err == nil {
		t.Fatal("overlapping package without dependency was accepted")
	}
	base.Tasks[1].DependsOn = []string{"a"}
	if err := svc.validatePlan(&base); err == nil {
		t.Fatal("plan without verifier QA task was accepted")
	}
	base.Tasks = append(base.Tasks, domain.Task{ID: "qa", Title: "qa", Spec: "s", WorkerID: "verifier", DependsOn: []string{"a", "b"}})
	if err := svc.validatePlan(&base); err != nil {
		t.Fatalf("valid plan rejected: %v", err)
	}
}

func TestCompleteBatchReleasesRunningState(t *testing.T) {
	svc := New(Deps{SessionID: "ses_test"})
	svc.run.Tasks = []domain.Task{{ID: "T-1", Status: domain.TaskDone}}
	svc.mu.Lock()
	svc.running = true
	svc.run.Phase = domain.RunReviewing
	svc.mu.Unlock()
	if err := svc.completeBatch("done"); err != nil {
		t.Fatal(err)
	}
	snap := svc.Snapshot()
	if snap.Running || snap.Busy || snap.Run.Phase != domain.RunCompleted {
		t.Fatalf("completed run still active: running=%v busy=%v phase=%s", snap.Running, snap.Busy, snap.Run.Phase)
	}
	review := New(Deps{SessionID: "ses_test"})
	review.run.Tasks = []domain.Task{{ID: "T-1", Status: domain.TaskReview}}
	if err := review.completeBatch("done"); err == nil || review.Snapshot().Run.Phase == domain.RunCompleted {
		t.Fatal("completeBatch must not approve Review tasks implicitly")
	}
}
