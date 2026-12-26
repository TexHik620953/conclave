package tracker

import (
	"errors"
	"testing"
)

func pendingReview(t *testing.T, s *Service) *Task {
	t.Helper()
	ctx := t.Context()
	task, err := s.Create(ctx, CreateInput{Title: "review", Status: StatusReview}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.SaveResult(ctx, task.ID, "a", 1, "summary"); err != nil {
		t.Fatal(err)
	}
	task, err = s.Get(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	return task
}

func TestDecisionRollback(t *testing.T) {
	s := testTracker(t)
	task := pendingReview(t, s)
	ctx := t.Context()
	if _, err := s.db.Exec(`CREATE TRIGGER stop_transition BEFORE INSERT ON tracker_events WHEN NEW.type='transition' BEGIN SELECT RAISE(ABORT,'event unavailable'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, task.ID, StatusDone, "user"); err == nil {
		t.Fatal("transition ignored event failure")
	}
	got, _ := s.Get(ctx, task.ID)
	results, _ := s.Results(ctx, task.ID)
	if got.Status != StatusReview || results[0].Verdict != "pending" {
		t.Fatal("partial decision")
	}
}

func TestCancellationClosesReview(t *testing.T) {
	s := testTracker(t)
	task := pendingReview(t, s)
	ctx := t.Context()
	if _, err := s.Transition(ctx, task.ID, StatusBlocked, "user"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Transition(ctx, task.ID, StatusCancelled, "user"); err != nil {
		t.Fatal(err)
	}
	res, _ := s.Results(ctx, task.ID)
	if res[0].Verdict == "pending" || res[0].DecidedAt == nil {
		t.Fatal("cancelled task has pending result")
	}
}

func TestCompetingDecisions(t *testing.T) {
	s := testTracker(t)
	task := pendingReview(t, s)
	ctx := t.Context()
	done := make(chan error, 2)
	for _, to := range []TaskStatus{StatusReady, StatusDone} {
		go func() { _, err := s.TransitionAt(ctx, task.ID, task.Revision, to, "reviewer", string(to)); done <- err }()
	}
	a, b := <-done, <-done
	if a != nil {
		a, b = b, a
	}
	if a != nil || !errors.Is(b, ErrConflict) {
		t.Fatalf("expected one winner: %v %v", a, b)
	}
	got, _ := s.Get(ctx, task.ID)
	results, _ := s.Results(ctx, task.ID)
	comments, _ := s.Comments(ctx, task.ID)
	if len(comments) != 1 || comments[0].Body != string(got.Status) || results[0].Feedback != comments[0].Body {
		t.Fatalf("inconsistent decision: %+v %+v", results, comments)
	}
}

func TestStaleResultCannotBeApproved(t *testing.T) {
	s := testTracker(t)
	task := pendingReview(t, s)
	ctx := t.Context()
	if _, err := s.SaveResult(ctx, task.ID, "b", 2, "new"); err != nil {
		t.Fatal(err)
	}
	// Two attempts can finish within the same clock tick on Windows.
	if _, err := s.db.ExecContext(ctx, `UPDATE task_results SET created_at=? WHERE task_id=?`, "2026-01-01T00:00:00Z", task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := s.TransitionAt(ctx, task.ID, task.Revision, StatusDone, "user", "old"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	results, err := s.Results(ctx, task.ID)
	if err != nil || len(results) != 2 || results[0].Verdict != "pending" || results[1].Verdict != "superseded" {
		t.Fatal(results, err)
	}
}
