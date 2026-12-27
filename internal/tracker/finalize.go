package tracker

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/pathx"
)

// Outcome is immutable once published. Revision is the one returned when
// entering in_progress, before any model calls or Git changes.
type Outcome struct {
	TaskID, AttemptID, Owner   string
	Revision                   int64
	AttemptNo                  int
	To                         TaskStatus
	Cancelled                  bool
	Branch, Commit, RunID      string
	VerifyStatus, VerifyOutput string
	Summary                    string
	AgentID                    string
	Model, Effort              string
	Profile, ProfileVersion    string
	RetryReason                string
	StartedAt                  time.Time
}

type commitIntent struct {
	Outcome
	Dir, Parent string
}

// PrepareCommit runs before Git. A second call pins the actual commit SHA
// before publishing the outcome, including no-op and read-only attempts.
func (s *Service) PrepareCommit(ctx context.Context, o Outcome, dir, parent string) error {
	if o.To != StatusReview || dir == "" || parent == "" || o.Branch == "" {
		return ErrConflict
	}
	if err := s.requireBound(); err != nil {
		return err
	}
	if !pathx.Within(s.workspace, dir) {
		return fmt.Errorf("worktree %q is outside this workspace", dir)
	}
	payload, err := json.Marshal(commitIntent{o, dir, parent})
	if err != nil {
		return err
	}
	return requireOne(s.db.ExecContext(ctx, `INSERT INTO attempt_finalizations(attempt_id,task_id,payload)
		SELECT a.id,t.id,? FROM tracker_tasks t JOIN task_attempts a ON a.task_id=t.id JOIN tracker_claims c ON c.task_id=t.id
		WHERE t.project_id=? AND t.id=? AND t.revision=? AND t.status='in_progress' AND t.attempts=? AND t.claim_owner=?
		AND a.id=? AND a.worker=c.owner AND c.owner=t.claim_owner AND a.status='running' AND a.attempt_no=t.attempts
		AND julianday(c.expires_at)>julianday('now')
		ON CONFLICT(attempt_id) DO UPDATE SET payload=excluded.payload WHERE completed=0`,
		string(payload), s.projectID(), o.TaskID, o.Revision, o.AttemptNo, o.Owner, o.AttemptID))
}

func (s *Service) recoverCommits(ctx context.Context, expiredOnly bool) error {
	rows, err := s.db.QueryContext(ctx, `SELECT f.payload FROM attempt_finalizations f
		JOIN tracker_tasks t ON t.id=f.task_id JOIN task_attempts a ON a.id=f.attempt_id
		JOIN tracker_claims c ON c.task_id=t.id
		WHERE f.completed=0 AND t.project_id=? AND t.status='in_progress' AND a.status='running'
		AND (NOT ? OR julianday(c.expires_at)<=julianday('now'))`, s.projectID(), expiredOnly)
	if err != nil {
		return err
	}
	defer rows.Close()
	var intents []commitIntent
	for rows.Next() {
		var raw string
		var in commitIntent
		if err = rows.Scan(&raw); err != nil {
			return err
		}
		if err = json.Unmarshal([]byte(raw), &in); err != nil {
			return err
		}
		intents = append(intents, in)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	for _, in := range intents {
		if !pathx.Within(s.workspace, in.Dir) {
			in.To = StatusBlocked
			in.Commit = ""
			in.Summary = "Recovery blocked: recorded worktree path is outside this workspace: " + in.Dir
			if _, err = s.finalize(ctx, in.Outcome, true); err != nil && !errors.Is(err, ErrConflict) {
				return err
			}
			continue
		}
		repo := gitx.Repo{Dir: in.Dir}
		branch, bErr := repo.CurrentBranch(ctx)
		head, hErr := repo.Head(ctx)
		match := bErr == nil && hErr == nil && branch == in.Branch
		if match && in.Commit == "" {
			if head == in.Parent {
				// No identifiable commit: resume the existing checkpoint.
				continue
			}
			match, err = repo.MatchesAttempt(ctx, head, in.Parent, in.AttemptID)
			if err != nil {
				return err
			}
		} else {
			match = match && in.Commit == head
		}
		if match {
			in.Commit = head
		} else {
			in.To = StatusBlocked
			in.Commit = ""
			in.Summary = "Recovery blocked: Git branch or SHA differs from the recorded attempt. Inspect " + in.Dir + " before retrying."
		}
		if _, err = s.finalize(ctx, in.Outcome, true); err != nil && !errors.Is(err, ErrConflict) {
			return err
		}
	}
	return nil
}

func (s *Service) FinalizeAttempt(ctx context.Context, o Outcome) (string, error) {
	return s.finalize(ctx, o, false)
}

func (s *Service) finalize(ctx context.Context, o Outcome, recovery bool) (string, error) {
	if o.AttemptID == "" || o.Owner == "" || o.Revision <= 0 || o.AttemptNo <= 0 {
		return "", ErrConflict
	}
	status := "failed"
	switch o.To {
	case StatusReview:
		if o.Commit == "" || o.Branch == "" || strings.TrimSpace(o.Summary) == "" || o.VerifyStatus == "failed" {
			return "", fmt.Errorf("incomplete review outcome")
		}
		status = "review"
	case StatusReady:
		if o.Cancelled {
			status = "cancelled"
		}
	case StatusBacklog, StatusBlocked:
	default:
		return "", fmt.Errorf("invalid attempt outcome %s", o.To)
	}
	payload, err := json.Marshal(o)
	if err != nil {
		return "", err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	// Acquire the SQLite writer before reading the receipt. A concurrent
	// duplicate waits for commit and returns the original result ID.
	now := time.Now().Format(time.RFC3339Nano)
	err = requireOne(tx.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,updated_at=?,claim_owner='',claim_until=NULL,
		assignee=CASE WHEN ?='review' THEN assignee ELSE '' END,
		ready_at=CASE WHEN ?='ready' THEN ? ELSE ready_at END,
		failure_reason=CASE WHEN ?='backlog' THEN ? ELSE '' END,
		failure_at=CASE WHEN ?='backlog' THEN ? ELSE NULL END,
		branch=?,commit_hash=?,run_id=?,verify_status=?,verify_output=?
		WHERE project_id=? AND id=? AND revision=? AND status='in_progress' AND attempts=? AND claim_owner=?
		AND EXISTS(SELECT 1 FROM tracker_claims WHERE task_id=? AND owner=? AND (? OR julianday(expires_at)>julianday(?)))`,
		o.To, now, o.To, o.To, now, o.To, o.Summary, o.To, now, o.Branch, o.Commit, o.RunID, o.VerifyStatus, o.VerifyOutput,
		s.projectID(), o.TaskID, o.Revision, o.AttemptNo, o.Owner, o.TaskID, o.Owner, recovery, now))
	if errors.Is(err, ErrConflict) {
		var id string
		e := tx.QueryRowContext(ctx, `SELECT f.result_id FROM attempt_finalizations f JOIN tracker_tasks t ON t.id=f.task_id
			WHERE t.project_id=? AND f.attempt_id=? AND f.completed=1 AND f.payload=?`, s.projectID(), o.AttemptID, string(payload)).Scan(&id)
		if e == nil {
			return id, nil
		}
		if !errors.Is(e, sql.ErrNoRows) {
			return "", e
		}
	}
	if err != nil {
		return "", err
	}
	if err = requireOne(tx.ExecContext(ctx, `UPDATE task_attempts SET status=?,finished_at=?,branch=?,commit_hash=?
		WHERE task_id=? AND id=? AND worker=? AND attempt_no=? AND status='running'`,
		status, now, o.Branch, o.Commit, o.TaskID, o.AttemptID, o.Owner, o.AttemptNo)); err != nil {
		return "", err
	}
	if err = requireOne(tx.ExecContext(ctx, `DELETE FROM tracker_claims WHERE task_id=? AND owner=?`, o.TaskID, o.Owner)); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE task_results SET verdict='superseded',decided_by=?,decided_at=? WHERE task_id=? AND verdict='pending'`, o.Owner, now, o.TaskID); err != nil {
		return "", err
	}
	id := ""
	if o.To == StatusReview {
		id = domain.NewID("res")
		if _, err = tx.ExecContext(ctx, `INSERT INTO task_results(id,task_id,attempt_id,attempt_no,content,verdict,created_at) VALUES(?,?,?,?,?,'pending',?)`,
			id, o.TaskID, o.AttemptID, o.AttemptNo, o.Summary, now); err != nil {
			return "", err
		}
	}
	if o.Summary != "" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO tracker_comments(id,task_id,author,body,created_at) VALUES(?,?,?,?,?)`, domain.NewID("cmt"), o.TaskID, o.Owner, o.Summary, now); err != nil {
			return "", err
		}
	}
	if err = insertEventTx(ctx, tx, o.TaskID, "transition", o.Owner, "in_progress -> "+string(o.To)); err != nil {
		return "", err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO attempt_finalizations(attempt_id,task_id,payload,result_id,completed) VALUES(?,?,?,?,1)
		ON CONFLICT(attempt_id) DO UPDATE SET completed=1,payload=excluded.payload,result_id=excluded.result_id`, o.AttemptID, o.TaskID, string(payload), id); err != nil {
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	if o.To == StatusReady {
		_ = s.RefreshDependencyBlockers(ctx, o.TaskID)
	}
	s.refreshDependents(ctx, o.TaskID)
	s.publishBoard("task " + o.TaskID + ": " + string(o.To))
	if s.bus != nil {
		s.bus.Publish(domain.Event{
			Type: "task.finished", TaskID: o.TaskID, RunID: o.RunID,
			Payload: map[string]any{"outcome": status, "status": string(o.To)},
		})
	}
	return id, nil
}
