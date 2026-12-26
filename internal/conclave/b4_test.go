package conclave

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tools"
	"github.com/texhik/conclave/internal/tracker"
)

func TestRunScopedClaimAndMembership(t *testing.T) {
	_, tr := featureRepo(t)
	ctx := t.Context()
	a := createTrackerTask(t, tr, tracker.CreateInput{Title: "A", Status: tracker.StatusReady, RunID: "run_a", BatchID: "run_a", OriginSessionID: "ses_a"})
	b := createTrackerTask(t, tr, tracker.CreateInput{Title: "B", Status: tracker.StatusReady, RunID: "run_b", BatchID: "run_b", OriginSessionID: "ses_b"})
	manual := createTrackerTask(t, tr, tracker.CreateInput{Title: "manual", Status: tracker.StatusReady})
	claimed, err := tr.ClaimNextIn(ctx, tracker.RunScope("run_a"), "coder", nil, time.Minute)
	if err != nil || claimed == nil || claimed.ID != a.ID {
		t.Fatalf("run_a claim = %#v err=%v", claimed, err)
	}
	if claimed, err := tr.ClaimNextIn(ctx, tracker.RunScope("run_a"), "coder", nil, time.Minute); err != nil || claimed != nil {
		t.Fatalf("run_a claimed another task: %#v %v", claimed, err)
	}
	if err := tr.SetBatchID(ctx, b.ID, "run_a", "run_a"); err == nil {
		t.Fatal("run_a stole run_b task")
	}
	claimedB, err := tr.ClaimNextIn(ctx, tracker.RunScope("run_b"), "coder", nil, time.Minute)
	if err != nil || claimedB == nil || claimedB.ID != b.ID {
		t.Fatalf("run_b claim = %#v err=%v", claimedB, err)
	}
	claimedManual, err := tr.ClaimNextIn(ctx, tracker.RunScope("run_b"), "coder", nil, time.Minute)
	if err != nil || claimedManual != nil {
		t.Fatalf("run_b claimed manual task: %#v %v", claimedManual, err)
	}
	claimedManual, err = tr.ClaimNextIn(ctx, tracker.ProjectScope, "coder", nil, time.Minute)
	if err != nil || claimedManual == nil || claimedManual.ID != manual.ID {
		t.Fatalf("project claim = %#v err=%v", claimedManual, err)
	}
}

func TestRetryReviewDoesNotAdoptOtherRuns(t *testing.T) {
	_, tr := featureRepo(t)
	ctx := t.Context()
	a := createTrackerTask(t, tr, tracker.CreateInput{Title: "A", Status: tracker.StatusReview, RunID: "run_a", BatchID: "run_a"})
	b := createTrackerTask(t, tr, tracker.CreateInput{Title: "B", Status: tracker.StatusReview, RunID: "run_b", BatchID: "run_b"})
	manual := createTrackerTask(t, tr, tracker.CreateInput{Title: "manual", Status: tracker.StatusReview})
	svc := &Service{tasks: tr, cwd: t.TempDir(), run: &domain.Run{
		ID: "run_a", Phase: domain.RunFailed,
		Tasks: []domain.Task{{ID: a.ID, BoardID: a.ID, Title: "A", Status: domain.TaskReview}},
	}}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if err := svc.RetryReview(cancelCtx); err != nil {
		t.Fatal(err)
	}
	snap := svc.Snapshot()
	if len(snap.Run.Tasks) != 1 || snap.Run.Tasks[0].BoardID != a.ID {
		t.Fatalf("RetryReview adopted foreign tasks: %#v", snap.Run.Tasks)
	}
	gotB, _ := tr.Get(ctx, b.ID)
	gotManual, _ := tr.Get(ctx, manual.ID)
	if gotB.BatchID != "run_b" || gotManual.BatchID != "" {
		t.Fatalf("foreign membership changed: B=%+v manual=%+v", gotB, gotManual)
	}
	if err := svc.approveBoardTask(ctx, b.ID, "master-review", ""); err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("decision on another run: %v", err)
	}
	if err := svc.approveBoardTask(ctx, manual.ID, "master-review", ""); err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("decision on manual task: %v", err)
	}
	adopted, err := svc.AdoptOrphanReviewTasks(ctx)
	if err != nil || adopted != 1 {
		t.Fatalf("explicit orphan adoption = %d, %v", adopted, err)
	}
	gotManual, _ = tr.Get(ctx, manual.ID)
	if gotManual.BatchID != "run_a" || gotManual.RunID != "run_a" {
		t.Fatalf("manual orphan not adopted: %+v", gotManual)
	}
	gotB, _ = tr.Get(ctx, b.ID)
	if gotB.BatchID != "run_b" || gotB.RunID != "run_b" {
		t.Fatalf("foreign task adopted: %+v", gotB)
	}
	// One invalid decision rejects the whole review_results batch.
	a2 := createTrackerTask(t, tr, tracker.CreateInput{Title: "A2", Status: tracker.StatusReview, RunID: "run_a", BatchID: "run_a"})
	b2 := createTrackerTask(t, tr, tracker.CreateInput{Title: "B2", Status: tracker.StatusReview, RunID: "run_b", BatchID: "run_b"})
	svc.run.Tasks = []domain.Task{
		{ID: a2.ID, BoardID: a2.ID, Status: domain.TaskReview},
		{ID: b2.ID, BoardID: b2.ID, Status: domain.TaskReview},
	}
	args, _ := json.Marshal(map[string]any{"decisions": []map[string]string{
		{"task_id": a2.ID, "verdict": "approve"},
		{"task_id": b2.ID, "verdict": "approve"},
	}})
	tool := reviewResultsTool{svc: svc}
	if _, err := tool.Run(ctx, tools.Env{AgentID: "master-review"}, args); err == nil {
		t.Fatal("mixed-run review batch was accepted")
	}
	gotA2, _ := tr.Get(ctx, a2.ID)
	if gotA2.Status != tracker.StatusReview {
		t.Fatalf("partial batch applied: %+v", gotA2)
	}
}

func TestSubmitPlanKeepsOriginalGoalAndIteration(t *testing.T) {
	dir, tr := featureRepo(t)
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 10000}}}}}
	profile := config.Profile{
		Master:  config.AgentConfig{Model: "fake/m"},
		Agent:   config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m"}},
		Limits:  config.Limits{MaxIterations: 2},
	}
	st, err := store.Open(filepath.Join(t.TempDir(), "plan.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	svc := New(Deps{Config: cfg, Profile: profile, Tasks: tr, Store: st, SessionID: "ses_plan", Cwd: dir})
	ctx := t.Context()
	plan1 := domain.Plan{Goal: "original", Acceptance: []string{"original criterion"}, Tasks: []domain.Task{{
		ID: "t1", Title: "first", Spec: "first", WorkerID: "coder", WriteScope: []string{"a.txt"},
	}}}
	if err := svc.submitPlan(ctx, plan1); err != nil {
		t.Fatal(err)
	}
	snap := svc.Snapshot()
	if snap.Run.OriginalGoal != "original" || snap.Run.PoolGoal != "original" || len(snap.Run.Plans) != 1 || snap.Run.Iteration != 0 {
		t.Fatalf("initial run fields: %+v", snap.Run)
	}
	first := snap.PendingPlan.Tasks[0]
	bt, err := tr.Get(ctx, first.BoardID)
	if err != nil || bt.RunID != snap.Run.ID || bt.BatchID != snap.Run.ID {
		t.Fatalf("plan task membership: %+v %v", bt, err)
	}
	svc.mu.Lock()
	svc.pendingPlan = nil
	svc.run.Tasks = append([]domain.Task(nil), snap.PendingPlan.Tasks...)
	svc.run.Phase = domain.RunRunning
	svc.mu.Unlock()
	plan2 := domain.Plan{Goal: "pool goal", Tasks: []domain.Task{{
		ID: "t2", Title: "second", Spec: "second", WorkerID: "coder", WriteScope: []string{"b.txt"},
	}}}
	if err := svc.submitPlan(ctx, plan2); err != nil {
		t.Fatal(err)
	}
	snap = svc.Snapshot()
	if snap.Run.OriginalGoal != "original" || snap.Run.PoolGoal != "pool goal" || snap.Run.Goal != "original" || snap.Run.Iteration != 1 || len(snap.Run.Plans) != 2 {
		t.Fatalf("follow-up run fields: %+v", snap.Run)
	}
	svc.save()
	reloaded := New(Deps{Config: cfg, Profile: profile, Tasks: tr, Store: st, SessionID: "ses_plan", Cwd: dir})
	rs := reloaded.Snapshot().Run
	if rs.OriginalGoal != "original" || rs.PoolGoal != "pool goal" || rs.Iteration != 1 || len(rs.Plans) != 2 || len(rs.OriginalAcceptance) != 1 {
		t.Fatalf("run fields lost on restart: %+v", rs)
	}
	if err := svc.submitPlan(ctx, plan2); err == nil {
		t.Fatal("duplicate follow-up plan accepted")
	}
	svc.mu.Lock()
	svc.planSubmitted = false
	svc.mu.Unlock()
	if err := svc.submitPlan(ctx, plan2); err == nil || !strings.Contains(err.Error(), "maximum iterations") {
		t.Fatalf("iteration limit not enforced: %v", err)
	}
}

func TestFollowUpReplacementCancelsOnlyLinkedFailure(t *testing.T) {
	dir, tr := featureRepo(t)
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 10000}}}}}
	profile := config.Profile{
		Master: config.AgentConfig{Model: "fake/m"}, Agent: config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m"}}, Limits: config.Limits{MaxIterations: 4},
	}
	svc := New(Deps{Config: cfg, Profile: profile, Tasks: tr, SessionID: "ses_replace", Cwd: dir})
	ctx := t.Context()
	old1 := createTrackerTask(t, tr, tracker.CreateInput{Title: "old1", Status: tracker.StatusBacklog, RunID: svc.run.ID, BatchID: svc.run.ID})
	old2 := createTrackerTask(t, tr, tracker.CreateInput{Title: "old2", Status: tracker.StatusBacklog, RunID: svc.run.ID, BatchID: svc.run.ID})
	if err := tr.FailToBacklog(ctx, old1.ID, "coder", "failed"); err != nil {
		t.Fatal(err)
	}
	if err := tr.FailToBacklog(ctx, old2.ID, "coder", "two attempts failed"); err != nil {
		t.Fatal(err)
	}
	review := createTrackerTask(t, tr, tracker.CreateInput{Title: "unresolved", Status: tracker.StatusReview, RunID: svc.run.ID, BatchID: svc.run.ID})
	svc.mu.Lock()
	svc.run.Phase = domain.RunRunning
	svc.run.Tasks = []domain.Task{
		{ID: old1.ID, BoardID: old1.ID, Title: "old1", Status: domain.TaskFailed},
		{ID: old2.ID, BoardID: old2.ID, Title: "old2", Status: domain.TaskFailed},
		{ID: review.ID, BoardID: review.ID, Title: "unresolved", Status: domain.TaskReview},
	}
	svc.mu.Unlock()
	// Duplicate replacements and replacing a non-failed task are rejected.
	bad := domain.Plan{Goal: "fix", Tasks: []domain.Task{
		{ID: "a", Title: "a", Spec: "a", WorkerID: "coder", WriteScope: []string{"a.txt"}, ReplacesTaskID: old2.ID},
		{ID: "b", Title: "b", Spec: "b", WorkerID: "coder", WriteScope: []string{"b.txt"}, ReplacesTaskID: old2.ID},
	}}
	if err := svc.submitPlan(ctx, bad); err == nil {
		t.Fatal("duplicate replacement accepted")
	}
	self := domain.Plan{Goal: "fix", Tasks: []domain.Task{{
		ID: "loop", Title: "loop", Spec: "loop", WorkerID: "coder", WriteScope: []string{"a.txt"}, ReplacesTaskID: "loop",
	}}}
	if err := svc.submitPlan(ctx, self); err == nil {
		t.Fatal("same-plan replacement cycle accepted")
	}
	good := domain.Plan{Goal: "replace one", Tasks: []domain.Task{{
		ID: "fix1", Title: "fix1", Spec: "fix1", WorkerID: "coder", WriteScope: []string{"a.txt"}, ReplacesTaskID: old2.ID,
	}}}
	if err := svc.submitPlan(ctx, good); err != nil {
		t.Fatal(err)
	}
	pending := svc.Snapshot().Run.Plan
	if pending.Tasks[0].ReplacesTaskID != old2.ID {
		t.Fatalf("replacement mapping = %+v", pending.Tasks[0])
	}
	bt, _ := tr.Get(ctx, pending.Tasks[0].BoardID)
	if bt.ReplacesTaskID != old2.ID {
		t.Fatalf("board replacement link = %+v", bt)
	}
	svc.mu.Lock()
	svc.run.Tasks = append(svc.run.Tasks, pending.Tasks...)
	svc.mu.Unlock()
	svc.cancelSupersededFailedTasks(ctx)
	gotOld1, _ := tr.Get(ctx, old1.ID)
	gotOld2, _ := tr.Get(ctx, old2.ID)
	gotReview, _ := tr.Get(ctx, review.ID)
	if gotReview.Status != tracker.StatusReview {
		t.Fatalf("new pool implicitly approved unresolved Review task: %s", gotReview.Status)
	}
	if gotOld1.Status != tracker.StatusBacklog || gotOld2.Status != tracker.StatusCancelled {
		t.Fatalf("only linked failure should be cancelled: old1=%s old2=%s", gotOld1.Status, gotOld2.Status)
	}
	if !strings.Contains(gotOld2.CancelReason, pending.Tasks[0].BoardID) {
		t.Fatalf("cancel reason = %q", gotOld2.CancelReason)
	}
	// One unresolved failure still blocks finishing.
	svc.syncRunFromBoard([]tracker.Task{*gotOld1, *gotOld2})
	svc.mu.Lock()
	for i := range svc.run.Tasks {
		if svc.run.Tasks[i].BoardID == pending.Tasks[0].BoardID {
			svc.run.Tasks[i].Status = domain.TaskDone
		}
	}
	svc.run.OriginalGoal = "finish work"
	svc.mu.Unlock()
	if err := svc.canFinish(); err == nil || !strings.Contains(err.Error(), "failed") {
		t.Fatalf("finish with unreplaced failure: %v", err)
	}
}

func TestSyncRunFromBoardNeedsPlanning(t *testing.T) {
	cases := []struct {
		board   tracker.Task
		want    domain.TaskStatus
		wantErr string
	}{
		{tracker.Task{Status: tracker.StatusDone}, domain.TaskDone, ""},
		{tracker.Task{Status: tracker.StatusReview}, domain.TaskReview, ""},
		{tracker.Task{Status: tracker.StatusBlocked}, domain.TaskBlocked, ""},
		{tracker.Task{Status: tracker.StatusNeedsPlanning}, domain.TaskNeedsPlanning, "needs planning"},
		{tracker.Task{Status: tracker.StatusReady}, domain.TaskPending, ""},
		{tracker.Task{Status: tracker.StatusClaimed}, domain.TaskRunning, ""},
		{tracker.Task{Status: tracker.StatusInProgress}, domain.TaskRunning, ""},
		{tracker.Task{Status: tracker.StatusBacklog}, domain.TaskPending, ""},
		{tracker.Task{Status: tracker.StatusBacklog, FailureReason: "failed"}, domain.TaskFailed, "failed"},
		{tracker.Task{Status: tracker.StatusCancelled}, domain.TaskCanceled, ""},
		{tracker.Task{Status: "mystery"}, domain.TaskStatus("unknown"), "unknown board status"},
	}
	for _, tc := range cases {
		svc := &Service{run: &domain.Run{ID: "run_np", Tasks: []domain.Task{{ID: "CNC-1", BoardID: "CNC-1", Status: domain.TaskPending}}}}
		bt := tc.board
		bt.ID = "CNC-1"
		svc.syncRunFromBoard([]tracker.Task{bt})
		got := svc.Snapshot().Run.Tasks[0]
		if got.Status != tc.want {
			t.Fatalf("status %q mapped to %q, want %q", tc.board.Status, got.Status, tc.want)
		}
		if tc.wantErr != "" {
			if err := svc.canFinish(); err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("canFinish(%q) = %v, want %q", tc.board.Status, err, tc.wantErr)
			}
		}
	}
	paused := &Service{run: &domain.Run{ID: "run_np", Phase: domain.RunRunning, Tasks: []domain.Task{{BoardID: "CNC-1", Status: domain.TaskNeedsPlanning}}}}
	paused.running = true
	paused.pauseForPlanning("CNC-1")
	snap := paused.Snapshot()
	if snap.Run.Phase != domain.RunPaused || !strings.Contains(snap.Run.Error, "needs planning") || snap.Running {
		t.Fatalf("planning pause = %+v", snap.Run)
	}
}

type b4ReviewClient struct {
	prompts []string
	calls   int
	taskID  string
}

func (f *b4ReviewClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	if len(req.Messages) > 0 {
		f.prompts = append(f.prompts, req.Messages[len(req.Messages)-1].Content)
	}
	switch f.calls {
	case 1:
		_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2, Requests: 1}})
		args, _ := json.Marshal(map[string]any{"decisions": []map[string]string{{"task_id": f.taskID, "verdict": "approve"}}})
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "d", Name: "review_results", Arguments: string(args)}})
		return sink(llm.Event{Type: llm.EventDone})
	case 2:
		_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 5, CompletionTokens: 1, Requests: 1}})
		return fmt.Errorf("model reached its output limit")
	default:
		_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 20, CompletionTokens: 4, Requests: 1}})
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "f", Name: "finish_run", Arguments: `{"summary":"done"}`}})
		return sink(llm.Event{Type: llm.EventDone})
	}
}

func TestReviewRetryUsesFreshStateAndKeepsAllUsage(t *testing.T) {
	dir, tr := featureRepo(t)
	ctx := t.Context()
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "review", Status: tracker.StatusReview, RunID: "run_retry", BatchID: "run_retry"})
	if _, err := tr.SaveResult(ctx, task.ID, "att", 1, "ready"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 100000, MaxOutput: 1000}}}}}
	profile := config.Profile{
		Master:  config.AgentConfig{Model: "fake/m", Effort: "high", MaxSteps: 5},
		Agent:   config.AgentConfig{Model: "fake/m", Effort: "medium"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m"}},
	}
	client := &b4ReviewClient{taskID: task.ID}
	svc := New(Deps{Config: cfg, Profile: profile, Tasks: tr, SessionID: "ses_retry_usage", Cwd: dir,
		Client: func(ref string) (llm.Client, llm.Model, error) {
			m, _ := cfg.ResolveModel(ref)
			return client, llm.ModelFromRef(ref, m), nil
		}})
	svc.run = &domain.Run{ID: "run_retry", Phase: domain.RunRunning, MaxIterations: 3, Tasks: []domain.Task{{
		ID: task.ID, BoardID: task.ID, Title: "review", Status: domain.TaskReview,
	}}}
	if err := svc.reviewWithMaster(ctx); err != nil {
		t.Fatal(err)
	}
	got, _ := tr.Get(ctx, task.ID)
	if got.Status != tracker.StatusDone {
		t.Fatalf("first review decision was lost: %s", got.Status)
	}
	if client.calls != 3 {
		t.Fatalf("calls = %d, want 3", client.calls)
	}
	if len(client.prompts) == 3 {
		// Retry prompt is rebuilt from state after the first tool call: the
		// approved task must no longer be listed as reviewable.
		reviewBlock := func(prompt string) string {
			start := strings.Index(prompt, "Reviewable tasks (status=review)")
			end := strings.Index(prompt, "Other tasks")
			if start < 0 || end <= start {
				return ""
			}
			return prompt[start:end]
		}
		if strings.Contains(reviewBlock(client.prompts[0]), "- (none)") {
			t.Fatal("first prompt did not list the review task")
		}
		if !strings.Contains(reviewBlock(client.prompts[2]), "- (none)") {
			t.Fatalf("retry prompt used stale report: %s", reviewBlock(client.prompts[2]))
		}
	}
	usage := svc.Snapshot().Run.Usage
	if usage.PromptTokens != 35 || usage.CompletionTokens != 7 {
		t.Fatalf("usage lost across retry: %+v", usage)
	}
}
