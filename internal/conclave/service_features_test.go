package conclave

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

func featureRepo(t *testing.T) (string, *tracker.Service) {
	t.Helper()
	dir := t.TempDir()
	git(t, dir, "init", "-q")
	git(t, dir, "config", "user.email", "test@example.com")
	git(t, dir, "config", "user.name", "test")
	git(t, dir, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "init")
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, tr
}

func createTrackerTask(t *testing.T, tr *tracker.Service, in tracker.CreateInput) tracker.Task {
	t.Helper()
	if in.Complexity == 0 {
		in.Complexity = 1
	}
	if in.Priority == 0 {
		in.Priority = 3
	}
	if in.Status == "" {
		in.Status = tracker.StatusReady
	}
	if in.CreatedBy == "" {
		in.CreatedBy = "user"
	}
	task, err := tr.Create(context.Background(), in, "user")
	if err != nil {
		t.Fatal(err)
	}
	return *task
}

func moveDone(t *testing.T, tr *tracker.Service, id string) {
	t.Helper()
	for _, to := range []tracker.TaskStatus{tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone} {
		if _, err := tr.Transition(context.Background(), id, to, "test"); err != nil {
			t.Fatalf("transition %s -> %s: %v", id, to, err)
		}
	}
}

func TestReviewReportIncludesDiffAndVerificationEvidence(t *testing.T) {
	dir, _ := featureRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "add hello")
	commitOut, err := execCommand(dir, "git", "rev-parse", "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	commit := strings.TrimSpace(commitOut)
	baseOut, _ := execCommand(dir, "git", "rev-parse", "HEAD~1")
	svc := &Service{run: &domain.Run{
		ID: "run_report", Goal: "ship feature", IntegrationDir: dir,
		Tasks: []domain.Task{{
			ID: "T-1", BoardID: "T-1", Title: "Add hello", WorkerID: "coder",
			Status: domain.TaskReview, Branch: "feature", BaseCommit: strings.TrimSpace(baseOut), Commit: commit,
			Acceptance: []string{"hello.txt exists"}, VerifyStatus: "passed",
			VerifyOutput: "verification: passed\n- go test ./...: exit 0",
			Summary:      "added hello",
		}},
	}}
	report := svc.buildReviewReport(context.Background())
	for _, want := range []string{
		"changed files: hello.txt", "diff stat:", "deterministic verification: passed",
		"verification: passed", "diff:", "+hello", "acceptance: hello.txt exists",
	} {
		if !strings.Contains(report, want) {
			t.Fatalf("review report missing %q:\n%s", want, report)
		}
	}
}

func TestAugmentTaskContextIncludesCompletedDependencies(t *testing.T) {
	dir, tr := featureRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "api.go"), []byte("package api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "add api")
	commit := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	dep := createTrackerTask(t, tr, tracker.CreateInput{Title: "Build API", Description: "api"})
	moveDone(t, tr, dep.ID)
	if err := tr.SetExecution(context.Background(), dep.ID, "branch", commit, "run_x"); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetVerification(context.Background(), dep.ID, "passed", "verification: passed"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.SaveResult(context.Background(), dep.ID, "att_1", 1, "API package is ready with exported functions"); err != nil {
		t.Fatal(err)
	}
	child := createTrackerTask(t, tr, tracker.CreateInput{Title: "Use API", Description: "use api"})
	if err := tr.SetDependencies(context.Background(), child.ID, []string{dep.ID}, "test"); err != nil {
		t.Fatal(err)
	}
	childPtr, _ := tr.Get(context.Background(), child.ID)
	svc := &Service{tasks: tr, sessionID: "ses"}
	if err := svc.augmentTaskContext(context.Background(), dir, childPtr); err != nil {
		t.Fatal(err)
	}
	updated, _ := tr.Get(context.Background(), child.ID)
	for _, want := range []string{"[dependency " + dep.ID + " commit ", "Title: Build API", "Verification: passed", "API package is ready", "Changed files: api.go"} {
		if !strings.Contains(updated.Context, want) {
			t.Fatalf("context missing %q:\n%s", want, updated.Context)
		}
	}
	// Calling again must not duplicate the dependency section.
	if err := svc.augmentTaskContext(context.Background(), dir, updated); err != nil {
		t.Fatal(err)
	}
	again, _ := tr.Get(context.Background(), child.ID)
	if strings.Count(again.Context, "[dependency "+dep.ID) != 1 {
		t.Fatalf("dependency duplicated:\n%s", again.Context)
	}
}

func TestMergeConflictCreatesFixTask(t *testing.T) {
	dir, tr := featureRepo(t)
	base := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	git(t, dir, "checkout", "-qb", "feat-a", base)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("A\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "A")
	revA := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	git(t, dir, "checkout", "-qb", "feat-b", base)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("B\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "B")
	revB := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	mainBranch := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "--abbrev-ref", "HEAD"))
	_ = mainBranch
	git(t, dir, "checkout", "-q", "feat-a")
	// Put main at a merge of feat-a so feat-b conflicts with it.
	git(t, dir, "checkout", "-q", "-B", "main", base)
	git(t, dir, "merge", "--no-ff", "--no-gpg-sign", "feat-a", "-m", "merge A")
	orig := createTrackerTask(t, tr, tracker.CreateInput{Title: "Task A", Description: "a", WriteScope: []string{"README.md"}, WorkerID: "coder"})
	svc := &Service{
		cfg: &config.Config{}, tasks: tr, sessionID: "ses", cwd: dir,
		run: &domain.Run{
			ID: "run_conflict", IntegrationDir: dir, IntegrationBranch: "integration",
			Tasks: []domain.Task{{
				ID: "T-1", BoardID: orig.ID, Title: "Task A", WorkerID: "coder",
				Branch: "feat-b", Commit: revB, Status: domain.TaskDone, WriteScope: []string{"README.md"},
			}},
		},
	}
	_ = revA
	// feat-b merges with feat-a? No: both changed README from base, so conflict.
	merged, conflictFix, err := svc.mergeApprovedTasks(context.Background())
	if err != nil {
		t.Fatalf("merge conflict should be routed to a fix task: %v", err)
	}
	if merged != 0 || !conflictFix {
		t.Fatalf("merged=%d conflictFix=%v", merged, conflictFix)
	}
	tasks, err := tr.List(context.Background(), tracker.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("tasks = %d, want original + fix", len(tasks))
	}
	var fix *tracker.Task
	for i := range tasks {
		if strings.HasPrefix(tasks[i].Title, "Resolve integration conflict for ") {
			fix = &tasks[i]
		}
	}
	if fix == nil || fix.BatchID != "run_conflict" || fix.WriteScope[0] != "README.md" || fix.BaseCommit == "" {
		t.Fatalf("fix task = %#v", fix)
	}
	if status := strings.TrimSpace(mustExecCommand(t, dir, "git", "status", "--porcelain")); status != "" {
		t.Fatalf("integration worktree left dirty: %q", status)
	}
	readme, _ := os.ReadFile(filepath.Join(dir, "README.md"))
	if strings.TrimSpace(string(readme)) != "A" {
		t.Fatalf("conflicting merge changed README: %q", readme)
	}
	// Once the fix task exists, later merge passes must skip the original
	// conflicting branch instead of creating another fix task forever.
	git(t, dir, "checkout", "-qb", "fix-b", "main")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("B fixed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", ".")
	git(t, dir, "commit", "-qm", "fix B")
	revFix := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	git(t, dir, "checkout", "-q", "main")
	git(t, dir, "merge", "--no-ff", "--no-gpg-sign", "fix-b", "-m", "merge fix B")
	svc.mu.Lock()
	svc.run.Tasks = append(svc.run.Tasks, domain.Task{
		ID: fix.ID, BoardID: fix.ID, Title: fix.Title, WorkerID: "coder",
		Branch: "fix-b", Commit: revFix, Status: domain.TaskDone,
	})
	svc.mu.Unlock()
	merged, conflictFix, err = svc.mergeApprovedTasks(context.Background())
	if err != nil || merged != 0 || conflictFix {
		t.Fatalf("second merge pass: merged=%d conflictFix=%v err=%v", merged, conflictFix, err)
	}
	all, _ := tr.List(context.Background(), tracker.Filter{})
	if len(all) != 2 {
		t.Fatalf("duplicate conflict fix task created: %d tasks", len(all))
	}
	_ = event.New()
	_ = llm.Model{}
}

func TestIntegrationVerificationGateRunsAtFinish(t *testing.T) {
	dir, tr := featureRepo(t)
	cfg := &config.Config{
		Verification: config.VerificationConfig{Commands: []string{"test -e hello.txt"}},
		Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", Models: map[string]config.Model{
			"master": {Context: 100000, MaxOutput: 1000}, "worker": {Context: 100000, MaxOutput: 1000},
		}}},
	}
	profile := config.Profile{
		Master:  config.AgentConfig{Model: "fake/master", Effort: "high"},
		Agent:   config.AgentConfig{Model: "fake/worker", Effort: "medium"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/worker", Instances: 1}},
		Limits:  config.Limits{MaxParallel: 2, MaxIterations: 3},
	}
	masterReview := false
	svc := New(Deps{
		Config: cfg, Profile: profile, Store: nil, Tasks: tr, Bus: event.New(), SessionID: "ses_verify", Cwd: dir,
		Client: func(ref string) (llm.Client, llm.Model, error) {
			m, err := cfg.ResolveModel(ref)
			if err != nil {
				return nil, llm.Model{}, err
			}
			model := llm.ModelFromRef(ref, m)
			if ref == "fake/master" {
				c := &fakeMasterClient{review: masterReview}
				masterReview = true
				return c, model, nil
			}
			return &fakeWorkerClient{}, model, nil
		},
	})
	if err := svc.Send(context.Background(), "make hello.txt"); err != nil {
		t.Fatal(err)
	}
	if err := svc.Approve(context.Background()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.Snapshot()
		if snap.Run.Phase == domain.RunCompleted || snap.Run.Phase == domain.RunFailed {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	snap := svc.Snapshot()
	if snap.Run.Phase != domain.RunCompleted {
		t.Fatalf("phase=%s error=%s", snap.Run.Phase, snap.Run.Error)
	}
	if snap.Run.IntegrationVerifyStatus != "passed" || !strings.Contains(snap.Run.IntegrationVerifyOutput, "test -e hello.txt") {
		t.Fatalf("integration verification = %q %q", snap.Run.IntegrationVerifyStatus, snap.Run.IntegrationVerifyOutput)
	}
	_ = tr
}

func TestIntegrationVerificationFailureStopsFinish(t *testing.T) {
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test -e missing.file"}}}
	dir := t.TempDir()
	svc := &Service{cfg: cfg, cwd: dir, run: &domain.Run{ID: "run_vf", IntegrationDir: dir}}
	err := svc.verifyIntegration(context.Background())
	if err == nil || !strings.Contains(err.Error(), "verification: failed") {
		t.Fatalf("error = %v", err)
	}
	if svc.Snapshot().Run.IntegrationVerifyStatus != "failed" {
		t.Fatalf("status = %q", svc.Snapshot().Run.IntegrationVerifyStatus)
	}
}

func TestScopeBlockedErrorLeavesTaskBlockedInServiceRun(t *testing.T) {
	// Unit-level check for the classifier in board is covered there; keep a
	// guard that a blocked board task is rejected by canFinish.
	svc := &Service{run: &domain.Run{ID: "run_block", Tasks: []domain.Task{{ID: "T-1", Status: domain.TaskBlocked}}}}
	if err := svc.canFinish(); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("canFinish = %v", err)
	}
}

func execCommand(dir, name string, args ...string) (string, error) {
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func mustExecCommand(t *testing.T, dir, name string, args ...string) string {
	t.Helper()
	out, err := execCommand(dir, name, args...)
	if err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
	return out
}

func TestCleanupTaskCheckpointRemovesResumeFile(t *testing.T) {
	dir := t.TempDir()
	boardDir := filepath.Join(dir, ".conclave", "board", "repo")
	if err := os.MkdirAll(boardDir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(boardDir, "T-1.resume.json")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanupTaskCheckpoint(dir, "T-1")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("checkpoint still exists: %v", err)
	}
}

type retryReviewClient struct {
	calls   int
	efforts []string
}

func (f *retryReviewClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	f.efforts = append(f.efforts, req.Effort)
	if f.calls == 1 {
		return fmt.Errorf("model reached its output limit (32768 tokens generated); continue or increase the output limit")
	}
	_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{
		ID: "finish", Name: "finish_run", Arguments: `{"summary":"done"}`,
	}})
	_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestReviewRetriesOnceAfterOutputLimit(t *testing.T) {
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 100000, MaxOutput: 1000}}}}}
	profile := config.Profile{
		Master:  config.AgentConfig{Model: "fake/m", Effort: "high", MaxSteps: 5},
		Agent:   config.AgentConfig{Model: "fake/m", Effort: "medium"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m"}},
	}
	client := &retryReviewClient{}
	svc := New(Deps{
		Config: cfg, Profile: profile, SessionID: "ses_retry_review", Cwd: t.TempDir(),
		Client: func(ref string) (llm.Client, llm.Model, error) {
			m, _ := cfg.ResolveModel(ref)
			return client, llm.ModelFromRef(ref, m), nil
		},
	})
	svc.run.Tasks = []domain.Task{{ID: "T-1", Title: "done task", Status: domain.TaskDone}}
	if err := svc.reviewWithMaster(context.Background()); err != nil {
		t.Fatalf("review should retry and succeed: %v", err)
	}
	if client.calls != 2 {
		t.Fatalf("calls = %d, want 2", client.calls)
	}
	if len(client.efforts) != 2 || client.efforts[0] != "high" || client.efforts[1] != "medium" {
		t.Fatalf("efforts = %v", client.efforts)
	}
}

func TestCanFinishIgnoresCancelledSupersededTasks(t *testing.T) {
	svc := &Service{run: &domain.Run{ID: "run_cancel", Tasks: []domain.Task{
		{ID: "T-1", Status: domain.TaskDone},
		{ID: "T-2", Status: domain.TaskCanceled, CancelReason: "superseded"},
		{ID: "T-3", Status: domain.TaskDone, ReplacesTaskID: "T-2"},
	}}}
	if err := svc.canFinish(); err != nil {
		t.Fatalf("cancelled superseded task should not block finish: %v", err)
	}
	svc.run.Tasks = append(svc.run.Tasks, domain.Task{ID: "T-4", Status: domain.TaskCanceled})
	if err := svc.canFinish(); err == nil || !strings.Contains(err.Error(), "without a replacement or explicit reason") {
		t.Fatalf("unexplained cancellation must block finish: %v", err)
	}
}

func TestCanFinishRequiresCompletedResearch(t *testing.T) {
	svc := &Service{run: &domain.Run{ID: "run_research", Goal: "research topic", Tasks: []domain.Task{
		{ID: "R-1", Kind: "research", Status: domain.TaskCanceled, CancelReason: "superseded"},
		{ID: "R-2", Kind: "work", Status: domain.TaskDone, ReplacesTaskID: "R-1"},
	}}}
	if err := svc.canFinish(); err == nil {
		t.Fatal("research goal finished without a completed research task")
	}
}

func TestNormalizeReviewDecisionsRepairsMalformedOutput(t *testing.T) {
	got, err := normalizeReviewDecisions([]reviewDecision{
		{TaskID: "TEAMRE-3", Verdict: "reject"},
		{Feedback: "missing tests"},
		{TaskID: "TEAMRE-3", Verdict: "reject", Feedback: "also wrong format"},
		{TaskID: "TEAMRE-4", Verdict: "approve"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("decisions = %#v", got)
	}
	if got[0].TaskID != "TEAMRE-3" || got[0].Verdict != "reject" || !strings.Contains(got[0].Feedback, "missing tests") || !strings.Contains(got[0].Feedback, "also wrong format") {
		t.Fatalf("merged decision = %#v", got[0])
	}
	if got[1].TaskID != "TEAMRE-4" {
		t.Fatalf("second decision = %#v", got[1])
	}
	if _, err := normalizeReviewDecisions([]reviewDecision{
		{TaskID: "TEAMRE-3", Verdict: "approve"},
		{TaskID: "TEAMRE-3", Verdict: "reject"},
	}); err == nil {
		t.Fatal("conflicting verdicts must reject the whole batch")
	}
}

func TestSetPendingTaskBasesRefreshesAfterIntegrationMerge(t *testing.T) {
	dir, tr := featureRepo(t)
	head := strings.TrimSpace(mustExecCommand(t, dir, "git", "rev-parse", "HEAD"))
	dep := createTrackerTask(t, tr, tracker.CreateInput{Title: "dependency", Description: "dep"})
	moveDone(t, tr, dep.ID)
	if err := tr.SetExecution(context.Background(), dep.ID, "dep-branch", head, "run_bases"); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetVerification(context.Background(), dep.ID, "passed", "passed"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.SaveResult(context.Background(), dep.ID, "att", 1, "dependency ready"); err != nil {
		t.Fatal(err)
	}
	child := createTrackerTask(t, tr, tracker.CreateInput{Title: "dependent", Description: "child", WriteScope: []string{"child.txt"}})
	if err := tr.SetBaseCommit(context.Background(), child.ID, "old-base"); err != nil {
		t.Fatal(err)
	}
	if err := tr.SetDependencies(context.Background(), child.ID, []string{dep.ID}, "test"); err != nil {
		t.Fatal(err)
	}
	svc := &Service{
		tasks: tr, sessionID: "ses_bases", cwd: dir,
		run: &domain.Run{
			ID: "run_bases", IntegrationDir: dir,
			Tasks: []domain.Task{
				{ID: dep.ID, BoardID: dep.ID, Title: dep.Title, Status: domain.TaskDone, Commit: head},
				{ID: child.ID, BoardID: child.ID, Title: child.Title, Status: domain.TaskPending},
			},
		},
	}
	if err := svc.setPendingTaskBases(context.Background()); err != nil {
		t.Fatal(err)
	}
	got, err := tr.Get(context.Background(), child.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.BaseCommit != head {
		t.Fatalf("dependent base = %q, want current integration head %q", got.BaseCommit, head)
	}
	if !strings.Contains(got.Context, "[dependency "+dep.ID+" commit ") {
		t.Fatalf("dependent context was not refreshed: %s", got.Context)
	}
}
