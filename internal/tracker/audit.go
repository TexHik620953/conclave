package tracker

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

type Issue struct {
	TaskID string `json:"task_id"`
	Detail string `json:"detail"`
}

// Audit reads persisted state without repairing it. It can run before the
// importer/migration on an old database to explain what will change.
func (s *Service) Audit(ctx context.Context) ([]Issue, error) {
	return AuditDB(ctx, s.db, s.projectID())
}

func AuditDB(ctx context.Context, db *sql.DB, projectID string) ([]Issue, error) {
	var exists int
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='tracker_tasks'`).Scan(&exists); err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, nil
	}
	filter := ""
	var args []any
	if projectID != "" {
		filter = " AND t.project_id=?"
		args = append(args, projectID)
	}
	queries := []struct{ detail, sql string }{
		{"review task must have exactly one pending result", `SELECT t.id, CAST(cnt AS TEXT) FROM tracker_tasks t
			JOIN (SELECT task_id, COUNT(*) cnt FROM task_results WHERE verdict='pending' GROUP BY task_id) r ON r.task_id=t.id
			WHERE t.status='review' AND cnt<>1` + filter},
		{"review task has no result", `SELECT t.id, 'no result' FROM tracker_tasks t
			WHERE t.status='review' AND NOT EXISTS (SELECT 1 FROM task_results r WHERE r.task_id=t.id)` + filter},
		{"pending result on task outside review", `SELECT r.task_id, t.status FROM task_results r JOIN tracker_tasks t ON t.id=r.task_id
			WHERE r.verdict='pending' AND t.status<>'review'` + filter},
		{"multiple running attempts", `SELECT task_id, CAST(COUNT(*) AS TEXT) FROM task_attempts WHERE status='running' GROUP BY task_id HAVING COUNT(*)>1`},
		{"running attempt on inactive task", `SELECT a.task_id, t.status FROM task_attempts a JOIN tracker_tasks t ON t.id=a.task_id
			WHERE a.status='running' AND t.status<>'in_progress'` + filter},
		{"active task without running attempt", `SELECT t.id, t.status FROM tracker_tasks t WHERE t.status='in_progress'
			AND NOT EXISTS (SELECT 1 FROM task_attempts a WHERE a.task_id=t.id AND a.status='running')` + filter},
		{"claim does not match active task", `SELECT c.task_id, t.status FROM tracker_claims c LEFT JOIN tracker_tasks t ON t.id=c.task_id
			WHERE t.id IS NULL OR t.status NOT IN ('claimed','in_progress') OR t.claim_owner<>c.owner`},
	}
	var issues []Issue
	for _, q := range queries {
		rows, err := db.QueryContext(ctx, q.sql, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id, detail string
			if err := rows.Scan(&id, &detail); err != nil {
				rows.Close()
				return nil, err
			}
			issues = append(issues, Issue{TaskID: id, Detail: fmt.Sprintf("%s (%s)", q.detail, detail)})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	return issues, nil
}

// resolveLegacyPending closes stale pending results without approving work.
// Older databases could lose the transition after saving a result.
func (s *Service) resolveLegacyPending() {
	ctx := context.Background()
	now := time.Now().Format(time.RFC3339Nano)
	rows, err := s.db.QueryContext(ctx, `SELECT r.task_id FROM task_results r JOIN tracker_tasks t ON t.id=r.task_id
		WHERE r.verdict='pending' AND t.status<>'review'`)
	if err != nil {
		return
	}
	var ids []string
	seen := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil && !seen[id] {
			seen[id] = true
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		_, _ = s.db.ExecContext(ctx, `UPDATE task_results SET verdict='rejected',decided_at=?,decided_by='legacy'
			WHERE task_id=? AND verdict='pending'`, now, id)
		_ = s.addEvent(ctx, id, "result.rejected", "legacy", "stale pending result closed by migration")
	}
	rows, err = s.db.QueryContext(ctx, `SELECT task_id FROM task_results WHERE verdict='pending' GROUP BY task_id HAVING COUNT(*)>1`)
	if err != nil {
		return
	}
	ids = nil
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		var keep string
		if err := s.db.QueryRowContext(ctx, `SELECT id FROM task_results WHERE task_id=? AND verdict='pending'
			ORDER BY created_at DESC, id DESC LIMIT 1`, id).Scan(&keep); err != nil {
			continue
		}
		_, _ = s.db.ExecContext(ctx, `UPDATE task_results SET verdict='superseded',decided_at=?,decided_by='legacy'
			WHERE task_id=? AND verdict='pending' AND id<>?`, now, id, keep)
		_ = s.addEvent(ctx, id, "result.superseded", "legacy", "duplicate pending result closed by migration")
	}
}
