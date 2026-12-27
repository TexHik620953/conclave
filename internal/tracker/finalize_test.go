package tracker

import (
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/store"
)

func startOutcome(t *testing.T, s *Service) Outcome {
	t.Helper()
	ctx := t.Context()
	claimed, err := s.ClaimNext(ctx, "coder", nil, time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v", err)
	}
	task, err := s.TransitionAt(ctx, claimed.ID, claimed.Revision, StatusInProgress, "coder", "")
	if err != nil {
		t.Fatal(err)
	}
	a, err := s.StartAttempt(ctx, task.ID, task.Attempts, "agent", "coder", "mock")
	if err != nil {
		t.Fatal(err)
	}
	return Outcome{TaskID: task.ID, AttemptID: a.ID, Owner: "coder", Revision: task.Revision, AttemptNo: a.AttemptNo,
		To: StatusReview, Summary: "done", Commit: "abc", Branch: "result", VerifyStatus: "passed", VerifyOutput: "ok"}
}

func TestCommitRestart(t *testing.T) {
	for _, step := range []string{"before-git", "after-git", "after-sha", "after-finalize", "moved-head", "wrong-commit"} {
		t.Run(step, func(t *testing.T) {
			dir := t.TempDir()
			ctx := t.Context()
			git := func(args ...string) string {
				cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir, "-c", "user.name=test", "-c", "user.email=test@example.com"}, args...)...)
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("%v: %s %v", args, out, err)
				}
				return strings.TrimSpace(string(out))
			}
			git("init", "-q", "-b", "result")
			git("commit", "-qm", "base", "--allow-empty")
			parent := git("rev-parse", "HEAD")
			path := filepath.Join(t.TempDir(), "state.db")
			open := func() *Service {
				st, err := store.Open(path)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { st.Close() })
				s, err := New(st.DB(), dir)
				if err != nil {
					t.Fatal(err)
				}
				return s
			}
			s := open()
			o := newOutcome(t, s)
			o.Commit = ""
			if err := s.PrepareCommit(ctx, o, dir, parent); err != nil {
				t.Fatal(err)
			}
			want := StatusReview
			switch step {
			case "before-git":
				want = StatusReady
			case "wrong-commit":
				git("commit", "-qm", "unrelated", "--allow-empty")
				want = StatusBlocked
			default:
				git("commit", "-qm", "implement\n\nConclave-Attempt: "+o.AttemptID, "--allow-empty")
				o.Commit = git("rev-parse", "HEAD")
				if step != "after-git" {
					if err := s.PrepareCommit(ctx, o, dir, parent); err != nil {
						t.Fatal(err)
					}
				}
				if step == "after-finalize" {
					if _, err := s.FinalizeAttempt(ctx, o); err != nil {
						t.Fatal(err)
					}
				}
				if step == "moved-head" {
					git("commit", "-qm", "later", "--allow-empty")
					want = StatusBlocked
				}
			}
			for range 2 {
				if err := s.db.Close(); err != nil {
					t.Fatal(err)
				}
				s = open()
				if _, err := s.RecoverInterrupted(ctx, "restart"); err != nil {
					t.Fatal(err)
				}
				task, err := s.Get(ctx, o.TaskID)
				if err != nil || task.Status != want {
					t.Fatalf("want %s, got %+v %v", want, task, err)
				}
				res, err := s.Results(ctx, o.TaskID)
				if err != nil {
					t.Fatal(err)
				}
				if want == StatusReview {
					if len(res) != 1 || res[0].Verdict != "pending" || res[0].AttemptID != o.AttemptID || task.Commit != o.Commit {
						t.Fatal(task, res)
					}
				} else if len(res) != 0 {
					t.Fatal("unexpected result", res)
				}
			}
		})
	}
}

func newOutcome(t *testing.T, s *Service) Outcome {
	t.Helper()
	if _, err := s.Create(t.Context(), CreateInput{Title: "result", Status: StatusReady}, "user"); err != nil {
		t.Fatal(err)
	}
	return startOutcome(t, s)
}

func TestFinalizeAtomicReplay(t *testing.T) {
	s := testTracker(t)
	ctx := t.Context()
	o := newOutcome(t, s)
	if _, err := s.StartAttempt(ctx, o.TaskID, 1, "other", "coder", "mock"); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for _, table := range []string{"task_results", "tracker_comments", "tracker_events", "attempt_finalizations"} {
		if _, err := s.db.Exec(`CREATE TRIGGER stop_write BEFORE INSERT ON ` + table + ` BEGIN SELECT RAISE(ABORT,'fault'); END`); err != nil {
			t.Fatal(err)
		}
		if _, err := s.FinalizeAttempt(ctx, o); err == nil {
			t.Fatal("ignored fault", table)
		}
		if _, err := s.db.Exec(`DROP TRIGGER stop_write`); err != nil {
			t.Fatal(err)
		}
		task, _ := s.Get(ctx, o.TaskID)
		a, _ := s.Attempts(ctx, o.TaskID)
		r, _ := s.Results(ctx, o.TaskID)
		c, _ := s.Comments(ctx, o.TaskID)
		if task.Status != StatusInProgress || task.Revision != o.Revision || task.Commit != "" || task.VerifyStatus != "" || a[0].Status != "running" || len(r)+len(c) != 0 {
			t.Fatalf("partial finalization after %s", table)
		}
		if err := s.Heartbeat(ctx, o.TaskID, o.Owner, o.Revision, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	bus := event.New()
	s.SetBus(bus)
	events, unsubscribe := bus.Subscribe()
	ids := make(chan string, 2)
	for range 2 {
		go func() {
			id, err := s.FinalizeAttempt(ctx, o)
			if err != nil {
				t.Error(err)
			}
			ids <- id
		}()
	}
	id, other := <-ids, <-ids
	if id == "" || id != other {
		t.Fatalf("duplicate ids: %q %q", id, other)
	}
	unsubscribe()
	finished := 0
	for ev := range events {
		if ev.Type == "task.finished" && ev.TaskID == o.TaskID {
			finished++
		}
	}
	if finished != 1 {
		t.Fatalf("duplicate finalization produced %d completion events", finished)
	}
	task, _ := s.Get(ctx, o.TaskID)
	results, _ := s.Results(ctx, o.TaskID)
	comments, _ := s.Comments(ctx, o.TaskID)
	if task.Status != StatusReview || task.Commit != o.Commit || task.VerifyOutput != "ok" || task.ClaimOwner != "" || task.ClaimUntil != nil || len(results) != 1 || results[0].ID != id || len(comments) != 1 {
		t.Fatal(task, results, comments)
	}
	o.Commit = "different"
	if _, err := s.FinalizeAttempt(ctx, o); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
}

func TestLateAttemptCannotReplaceReclaim(t *testing.T) {
	s := testTracker(t)
	ctx := t.Context()
	old := newOutcome(t, s)
	if _, err := s.db.Exec(`UPDATE tracker_claims SET expires_at='2000-01-01T00:00:00Z'`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.FinalizeAttempt(ctx, old); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	next := startOutcome(t, s)
	if err := s.Heartbeat(ctx, old.TaskID, old.Owner, old.Revision, time.Minute); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	for _, status := range []TaskStatus{StatusReview, StatusReady, StatusBacklog, StatusBlocked} {
		old.To = status
		if _, err := s.FinalizeAttempt(ctx, old); !errors.Is(err, ErrConflict) {
			t.Fatal(status, err)
		}
	}
	if _, err := s.FinalizeAttempt(ctx, next); err != nil {
		t.Fatal(err)
	}
	attempts, _ := s.Attempts(ctx, next.TaskID)
	if len(attempts) != 2 || attempts[0].Status != "interrupted" || attempts[1].Status != "review" {
		t.Fatal(attempts)
	}
}
