package tracker

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/store"
)

func testTracker(t *testing.T) *Service {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tr, err := New(st.DB(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return tr
}

func TestCreateTransitionClaimAndLease(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	task, err := tr.Create(ctx, CreateInput{
		Title: "fix it", Description: "desc", Context: "ctx",
		Complexity: 3, Priority: 4, Status: StatusReady, CreatedBy: "user",
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if task.ID == "" || task.ProjectID == "" {
		t.Fatalf("task = %#v", task)
	}
	if task.Status != StatusReady {
		t.Fatalf("status = %s", task.Status)
	}
	claimed, err := tr.ClaimNext(ctx, "coder", []WorkerSlot{{ID: "coder", Complexities: []int{3}}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if claimed == nil || claimed.ID != task.ID || claimed.Status != StatusClaimed {
		t.Fatalf("claimed = %#v", claimed)
	}
	if _, err := tr.ClaimNext(ctx, "coder2", nil, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Transition(ctx, task.ID, StatusInProgress, "coder"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Transition(ctx, task.ID, StatusReview, "coder"); err != nil {
		t.Fatal(err)
	}
	done, err := tr.Transition(ctx, task.ID, StatusDone, "reviewer")
	if err != nil {
		t.Fatal(err)
	}
	if done.Status != StatusDone {
		t.Fatalf("status = %s", done.Status)
	}
}

func TestClaimRespectsComplexityAndDependencies(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	a, _ := tr.Create(ctx, CreateInput{Title: "a", Complexity: 5, Priority: 5, Status: StatusReady, CreatedBy: "user"}, "user")
	b, _ := tr.Create(ctx, CreateInput{Title: "b", Complexity: 3, Priority: 3, Status: StatusReady, DependsOn: []string{a.ID}, CreatedBy: "user"}, "user")
	got, err := tr.ClaimNext(ctx, "cheap", []WorkerSlot{{ID: "cheap", Complexities: []int{1, 2}}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("claimed ineligible task %s", got.ID)
	}
	got, err = tr.ClaimNext(ctx, "mid", []WorkerSlot{{ID: "mid", Complexities: []int{3}}}, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if got != nil {
		t.Fatalf("claimed dependency task %s", got.ID)
	}
	if _, err := tr.AddComment(ctx, b.ID, "master", "note"); err != nil {
		t.Fatal(err)
	}
	comments, _ := tr.Comments(ctx, b.ID)
	if len(comments) != 1 {
		t.Fatalf("comments = %d", len(comments))
	}
}

func TestUpdatePreservesAssigneeAndValidatesTransitions(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	if _, err := tr.Create(ctx, CreateInput{Title: "bad status", Status: TaskStatus("bogus"), Complexity: 2, CreatedBy: "user"}, "user"); err == nil {
		t.Fatal("invalid initial status accepted")
	}
	task, err := tr.Create(ctx, CreateInput{Title: "fix it", Status: StatusReady, Complexity: 2, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	claimed, err := tr.ClaimNext(ctx, "coder", []WorkerSlot{{ID: "coder", Complexities: []int{2}}}, time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %#v %v", claimed, err)
	}
	updated, err := tr.Update(ctx, task.ID, CreateInput{
		Title: "renamed", Description: "desc", Complexity: 2, Priority: 3,
		Status: StatusClaimed, DependsOn: []string{"", " "},
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Title != "renamed" || updated.Assignee != "coder" || updated.Status != StatusClaimed {
		t.Fatalf("updated = %#v", updated)
	}
	if _, err := tr.Update(ctx, task.ID, CreateInput{Status: StatusDone}, "user"); err == nil {
		t.Fatal("invalid transition was accepted")
	}
	if _, err := tr.Update(ctx, task.ID, CreateInput{Title: "x", Status: StatusClaimed, DependsOn: []string{task.ID}}, "user"); err == nil {
		t.Fatal("self dependency was accepted")
	}
	if _, err := tr.Update(ctx, task.ID, CreateInput{Title: "x", Status: StatusClaimed, ParentID: task.ID}, "user"); err == nil {
		t.Fatal("self parent was accepted")
	}
	released, err := tr.Update(ctx, task.ID, CreateInput{
		Title: "renamed", Description: "desc", Complexity: 2, Priority: 3, Status: StatusReady,
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if released.Status != StatusReady || released.Assignee != "" {
		t.Fatalf("released = %#v", released)
	}
	cleared, err := tr.Update(ctx, task.ID, CreateInput{
		Title: "renamed", Description: "", Complexity: 2, Priority: 3, Status: StatusReady,
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if cleared.Description != "" {
		t.Fatalf("description was not cleared: %q", cleared.Description)
	}
}

func TestNeedsPlanningCanReturnToWorkflow(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	task, err := tr.Create(ctx, CreateInput{Title: "split", Status: StatusReady, Complexity: 3, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.SetTaskStatus(ctx, task.ID, StatusNeedsPlanning, "worker"); err != nil {
		t.Fatal(err)
	}
	ready, err := tr.Transition(ctx, task.ID, StatusReady, "user")
	if err != nil || ready.Status != StatusReady {
		t.Fatalf("ready = %#v, err = %v", ready, err)
	}
	if err := tr.SetTaskStatus(ctx, task.ID, StatusNeedsPlanning, "worker"); err != nil {
		t.Fatal(err)
	}
	done, err := tr.Transition(ctx, task.ID, StatusDone, "user")
	if err != nil || done.Status != StatusDone {
		t.Fatalf("done = %#v, err = %v", done, err)
	}
}

func TestDeleteTaskCleansResultsAndGuardsDependents(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	parent, err := tr.Create(ctx, CreateInput{Title: "parent", Status: StatusReady, Complexity: 2, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	child, err := tr.Create(ctx, CreateInput{Title: "child", Status: StatusReady, Complexity: 2, DependsOn: []string{parent.ID}, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.Delete(ctx, child.ID); err != nil {
		t.Fatal(err)
	}
	attempt, err := tr.StartAttempt(ctx, parent.ID, 1, "agent", "coder", "p/m")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.SaveResult(ctx, parent.ID, attempt.ID, 1, "result"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Delete(ctx, parent.ID); err != nil {
		t.Fatal(err)
	}
	var results, blockers int
	_ = tr.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_results WHERE task_id=?`, parent.ID).Scan(&results)
	_ = tr.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_blockers WHERE task_id=?`, parent.ID).Scan(&blockers)
	if results != 0 || blockers != 0 {
		t.Fatalf("orphaned task data: results=%d blockers=%d", results, blockers)
	}
	// Deleting a task that another task depends on must be rejected.
	a, err := tr.Create(ctx, CreateInput{Title: "a", Status: StatusReady, Complexity: 1, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Create(ctx, CreateInput{Title: "b", Status: StatusReady, Complexity: 1, DependsOn: []string{a.ID}, CreatedBy: "user"}, "user"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Delete(ctx, a.ID); err == nil {
		t.Fatal("task with dependent was deleted")
	}
}

func TestRecoverInterruptedTask(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	task, _ := tr.Create(ctx, CreateInput{Title: "recover", Complexity: 1, Priority: 3, Status: StatusReady, CreatedBy: "user"}, "user")
	claimed, _ := tr.ClaimNext(ctx, "coder", []WorkerSlot{{ID: "coder", Complexities: []int{1}}}, time.Minute)
	if claimed == nil {
		t.Fatal("task was not claimed")
	}
	_ = tr.StartTask(ctx, task.ID, "coder")
	attempt, err := tr.StartAttempt(ctx, task.ID, claimed.Attempts, "agent", "coder", "mock")
	if err != nil {
		t.Fatal(err)
	}
	n, err := tr.RecoverInterrupted(ctx, "restart")
	if err != nil || n != 1 {
		t.Fatalf("recovered=%d err=%v", n, err)
	}
	got, _ := tr.Get(ctx, task.ID)
	if got.Status != StatusReady || got.Assignee != "" {
		t.Fatalf("task = %#v", got)
	}
	attempts, _ := tr.Attempts(ctx, task.ID)
	if len(attempts) != 1 || attempts[0].Status != "interrupted" {
		t.Fatalf("attempts = %#v", attempts)
	}
	_ = attempt
}

func TestQueueStateMeta(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	tr.SetQueueRunning(ctx, true)
	if !tr.QueueRunning(ctx) {
		t.Fatal("queue state not stored")
	}
	tr.SetQueueRunning(ctx, false)
	if tr.QueueRunning(ctx) {
		t.Fatal("queue state not cleared")
	}
}

func TestAssignBatchMakesTasksReady(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	a, _ := tr.Create(ctx, CreateInput{Title: "a", Complexity: 2, Status: StatusBacklog, CreatedBy: "master"}, "master")
	b, _ := tr.Create(ctx, CreateInput{Title: "b", Complexity: 2, Status: StatusBacklog, CreatedBy: "master"}, "master")
	if err := tr.AssignBatch(ctx, []string{a.ID, b.ID}, "run-1"); err != nil {
		t.Fatal(err)
	}
	tasks, err := tr.ByBatch(ctx, "run-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tasks) != 2 {
		t.Fatalf("tasks = %d", len(tasks))
	}
	for _, task := range tasks {
		if task.Status != StatusReady || task.BatchID != "run-1" {
			t.Fatalf("task = %#v", task)
		}
	}
}

func TestFailedTaskCanBeRetried(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	task, err := tr.Create(ctx, CreateInput{Title: "retry", Status: StatusReady, Complexity: 2, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	task, err = tr.Transition(ctx, task.ID, StatusClaimed, "user")
	if err != nil {
		t.Fatal(err)
	}
	task, err = tr.Transition(ctx, task.ID, StatusInProgress, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.FailToBacklog(ctx, task.ID, "worker", "provider timeout"); err != nil {
		t.Fatal(err)
	}
	task, err = tr.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != StatusBacklog || task.FailureReason != "provider timeout" || task.FailureAt == nil {
		t.Fatalf("failed task = status %s reason %q at %v", task.Status, task.FailureReason, task.FailureAt)
	}
	task, err = tr.Transition(ctx, task.ID, StatusReady, "user")
	if err != nil {
		t.Fatal(err)
	}
	if task.Status != StatusReady || task.FailureReason != "" || task.FailureAt != nil {
		t.Fatalf("retried task = status %s reason %q at %v", task.Status, task.FailureReason, task.FailureAt)
	}
}

func TestDependencyBlockers(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	a, err := tr.Create(ctx, CreateInput{Title: "a", Status: StatusReady, Complexity: 2, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	b, err := tr.Create(ctx, CreateInput{Title: "b", Status: StatusReady, Complexity: 2, DependsOn: []string{a.ID}, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != StatusBlocked || len(b.Blockers) == 0 || b.Blockers[0].RefID != a.ID {
		t.Fatalf("blocked task = status %s blockers %#v", b.Status, b.Blockers)
	}
	for _, status := range []TaskStatus{StatusClaimed, StatusInProgress, StatusReview, StatusDone} {
		if _, err := tr.Transition(ctx, a.ID, status, "user"); err != nil {
			t.Fatal(err)
		}
	}
	b, err = tr.Get(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if b.Status != StatusReady {
		t.Fatalf("dependent status = %s blockers %#v", b.Status, b.Blockers)
	}
}

func TestResultVersionsAndVerdict(t *testing.T) {
	dir := t.TempDir()
	st, err := store.Open(filepath.Join(dir, "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	task, err := tr.Create(ctx, CreateInput{Title: "result", Status: StatusReady, Complexity: 2, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	task, _ = tr.Transition(ctx, task.ID, StatusClaimed, "worker")
	task, _ = tr.Transition(ctx, task.ID, StatusInProgress, "worker")
	if _, err := tr.SaveResult(ctx, task.ID, "att1", 1, "first result"); err != nil {
		t.Fatal(err)
	}
	task, _ = tr.Transition(ctx, task.ID, StatusReview, "worker")
	tr.SetPendingResultFeedback(ctx, task.ID, "fix the failing test")
	task, _ = tr.Transition(ctx, task.ID, StatusReady, "user")
	results, _ := tr.Results(ctx, task.ID)
	if len(results) != 1 || results[0].Verdict != "rejected" || results[0].Feedback != "fix the failing test" {
		t.Fatalf("after reject: %#v", results)
	}
	task, _ = tr.Transition(ctx, task.ID, StatusClaimed, "worker")
	task, _ = tr.Transition(ctx, task.ID, StatusInProgress, "worker")
	if _, err := tr.SaveResult(ctx, task.ID, "att2", 2, "second result"); err != nil {
		t.Fatal(err)
	}
	task, _ = tr.Transition(ctx, task.ID, StatusReview, "worker")
	task, _ = tr.Transition(ctx, task.ID, StatusDone, "user")
	results, _ = tr.Results(ctx, task.ID)
	if len(results) != 2 || results[0].Verdict != "approved" || results[1].Verdict != "rejected" {
		t.Fatalf("after approve: %#v", results)
	}
}

func TestWorkerIDRestrictsClaim(t *testing.T) {
	tr := testTracker(t)
	ctx := context.Background()
	task, err := tr.Create(ctx, CreateInput{
		Title: "implementation", Complexity: 2, Status: StatusReady, WorkerID: "coder", CreatedBy: "master",
	}, "master")
	if err != nil {
		t.Fatal(err)
	}
	if claimed, err := tr.ClaimNext(ctx, "researcher", []WorkerSlot{{ID: "researcher", Complexities: []int{2}}}, time.Minute); err != nil || claimed != nil {
		t.Fatalf("wrong worker claimed task: %#v %v", claimed, err)
	}
	claimed, err := tr.ClaimNext(ctx, "coder", []WorkerSlot{{ID: "coder", Complexities: []int{2}}}, time.Minute)
	if err != nil || claimed == nil || claimed.ID != task.ID || claimed.Assignee != "coder" {
		t.Fatalf("claimed = %#v, err = %v", claimed, err)
	}
}
