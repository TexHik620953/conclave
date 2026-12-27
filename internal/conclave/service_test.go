package conclave

import (
	"context"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

func git(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
}

func TestApplyRunPolicyRecordsFlagsAndControlsEarlyReview(t *testing.T) {
	disabled := false
	profile := config.Profile{Runtime: config.RuntimeConfig{EarlyReview: &disabled}}
	run := &domain.Run{ID: "run_policy"}
	applyRunPolicy(run, profile)
	if run.PolicyVersion != "runtime-v1:early-review=off,context-budget=on" || run.EarlyReview == nil || *run.EarlyReview || run.ContextBudget == nil || !*run.ContextBudget {
		t.Fatalf("run policy = %+v", run)
	}
	if earlyReviewAllowed(run) {
		t.Fatal("early review allowed when disabled")
	}
	if contextBudgetDisabled(run, profile) {
		t.Fatal("context budget disabled unexpectedly")
	}

}

func TestRuntimePolicyAutoDisablesAfterRecentFailures(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "policy.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	ctx := context.Background()
	save := func(id string, phase domain.RunPhase) {
		if err := st.SaveRun(ctx, &domain.Run{ID: id, SessionID: "ses_auto", Phase: phase, CreatedAt: time.Now(), UpdatedAt: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	save("run_old", domain.RunCompleted)
	save("run_fail1", domain.RunFailed)
	save("run_fail2", domain.RunFailed)
	svc := New(Deps{Store: st, SessionID: "ses_auto", Profile: config.Profile{}})
	run := svc.Snapshot().Run
	if run.EarlyReview == nil || *run.EarlyReview || run.ContextBudget == nil || *run.ContextBudget {
		t.Fatalf("runtime experiments should auto-disable: %+v", run)
	}
	if !strings.Contains(run.PolicyReason, "2 failures in the last 3") || !strings.Contains(run.PolicyVersion, "early-review=off") {
		t.Fatalf("policy metadata = %q %q", run.PolicyVersion, run.PolicyReason)
	}
	// A newer healthy streak re-enables experiments for later new runs.
	save("run_ok1", domain.RunCompleted)
	save("run_ok2", domain.RunCompleted)
	save("run_ok3", domain.RunCompleted)
	healthy := New(Deps{Store: st, SessionID: "ses_auto", Profile: config.Profile{}})
	next := healthy.Snapshot().Run
	if next.EarlyReview == nil || !*next.EarlyReview || next.ContextBudget == nil || !*next.ContextBudget || next.PolicyReason != "" {
		t.Fatalf("healthy streak should not auto-disable: %+v", next)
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
	svc.profile.Workers = []config.WorkerConfig{{ID: "analyst", Model: "fake/m", Tools: []string{"read_file"}}}
	analysis := domain.Plan{Tasks: []domain.Task{{ID: "spec", WorkerID: "analyst"}}}
	if err := svc.validatePlan(&analysis); err != nil || analysis.Tasks[0].Kind != "research" {
		t.Fatalf("inspect role should plan research: %v", err)
	}
	analysis.Tasks[0].WriteScope = []string{"spec.md"}
	if err := svc.validatePlan(&analysis); err == nil {
		t.Fatal("read-only analyst received a write scope")
	}
}

func TestPlanChecksWorkerComplexityBeforeCreatingBoardTasks(t *testing.T) {
	dir, tr := featureRepo(t)
	profile := config.Profile{Workers: []config.WorkerConfig{
		{ID: "coder", Model: "fake/standard", Complexity: []int{1, 2, 3}},
		{ID: "senior", Model: "fake/advanced", Complexity: []int{4, 5}},
	}}
	svc := New(Deps{Config: &config.Config{}, Profile: profile, Tasks: tr, SessionID: "ses_tiers", Cwd: dir})
	plan := domain.Plan{Goal: "feature", Tasks: []domain.Task{
		{ID: "docs", Title: "Document feature", WorkerID: "coder", WriteScope: []string{"docs"}},
		{ID: "ui", Title: "Build feature", WorkerID: "coder", Complexity: 5, WriteScope: []string{"web"}},
	}}
	if err := svc.submitPlan(t.Context(), plan); err == nil || !strings.Contains(err.Error(), "coder") || !strings.Contains(err.Error(), "complexity 5") {
		t.Fatalf("unschedulable plan error = %v", err)
	}
	if tasks, err := tr.List(t.Context(), tracker.Filter{}); err != nil || len(tasks) != 0 {
		t.Fatalf("rejected plan left tasks: %+v, %v", tasks, err)
	}
	plan.Tasks[1].WorkerID = "senior"
	if err := svc.submitPlan(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	got := svc.Snapshot().PendingPlan.Tasks
	if got[0].Complexity != 3 || got[0].Model != "fake/standard" || got[1].Model != "fake/advanced" {
		t.Fatalf("unexpected assignments: %+v", got)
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
