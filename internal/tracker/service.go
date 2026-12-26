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
	"github.com/texhik/conclave/internal/event"
)

type Service struct {
	db      *sql.DB
	project Project
	bus     *event.Bus
}

func (s *Service) SetBus(bus *event.Bus) { s.bus = bus }

func New(db *sql.DB, cwd string) (*Service, error) {
	s := &Service{db: db}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	_, _ = s.db.Exec(`ALTER TABLE tracker_tasks ADD COLUMN origin_session_id TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE tracker_tasks ADD COLUMN batch_id TEXT NOT NULL DEFAULT ''`)
	for _, col := range []string{
		`ALTER TABLE tracker_tasks ADD COLUMN requirements TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE tracker_tasks ADD COLUMN constraints TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE tracker_tasks ADD COLUMN verification TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE tracker_tasks ADD COLUMN out_of_scope TEXT NOT NULL DEFAULT '[]'`,
		`ALTER TABLE tracker_tasks ADD COLUMN complexity_reason TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tracker_tasks ADD COLUMN kind TEXT NOT NULL DEFAULT 'work'`,
		`ALTER TABLE tracker_tasks ADD COLUMN parent_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tracker_tasks ADD COLUMN worker_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tracker_tasks ADD COLUMN verify_status TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tracker_tasks ADD COLUMN verify_output TEXT NOT NULL DEFAULT ''`,
	} {
		_, _ = s.db.Exec(col)
	}
	p, err := s.ensureProject(context.Background(), DetectProject(cwd))
	if err != nil {
		return nil, err
	}
	s.project = p
	s.backfillResults()
	s.resolveLegacyPending()
	return s, nil
}

func (s *Service) Project() Project { return s.project }

func (s *Service) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS tracker_projects (
  id TEXT PRIMARY KEY,
  key TEXT NOT NULL UNIQUE,
  name TEXT NOT NULL,
  root TEXT NOT NULL,
  created_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS tracker_tasks (
  id TEXT PRIMARY KEY,
  project_id TEXT NOT NULL,
  number INTEGER NOT NULL,
  title TEXT NOT NULL,
  description TEXT NOT NULL DEFAULT '',
  context TEXT NOT NULL DEFAULT '',
  requirements TEXT NOT NULL DEFAULT '[]',
  constraints TEXT NOT NULL DEFAULT '[]',
  verification TEXT NOT NULL DEFAULT '[]',
  out_of_scope TEXT NOT NULL DEFAULT '[]',
  complexity INTEGER NOT NULL DEFAULT 3,
  complexity_reason TEXT NOT NULL DEFAULT '',
  priority INTEGER NOT NULL DEFAULT 3,
  status TEXT NOT NULL,
  component TEXT NOT NULL DEFAULT '',
  labels TEXT NOT NULL DEFAULT '[]',
  epic TEXT NOT NULL DEFAULT '',
  kind TEXT NOT NULL DEFAULT 'work',
  parent_id TEXT NOT NULL DEFAULT '',
  depends_on TEXT NOT NULL DEFAULT '[]',
  write_scope TEXT NOT NULL DEFAULT '[]',
  acceptance TEXT NOT NULL DEFAULT '[]',
  created_by TEXT NOT NULL,
  origin_session_id TEXT NOT NULL DEFAULT '',
  assignee TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',
  batch_id TEXT NOT NULL DEFAULT '',
  worker_id TEXT NOT NULL DEFAULT '',
  attempts INTEGER NOT NULL DEFAULT 0,
  branch TEXT NOT NULL DEFAULT '',
  base_commit TEXT NOT NULL DEFAULT '',
  commit_hash TEXT NOT NULL DEFAULT '',
  verify_status TEXT NOT NULL DEFAULT '',
  verify_output TEXT NOT NULL DEFAULT '',
  claim_owner TEXT NOT NULL DEFAULT '',
  claim_until TEXT,
  failure_reason TEXT NOT NULL DEFAULT '',
  failure_at TEXT,
  created_at TEXT NOT NULL,
  updated_at TEXT NOT NULL,
  ready_at TEXT,
  replaces_task_id TEXT NOT NULL DEFAULT '',
  cancel_reason TEXT NOT NULL DEFAULT '',
  UNIQUE(project_id, number)
);
CREATE INDEX IF NOT EXISTS tracker_tasks_project_status ON tracker_tasks(project_id,status,priority DESC,created_at);
CREATE INDEX IF NOT EXISTS tracker_tasks_updated ON tracker_tasks(project_id,updated_at DESC);
CREATE TABLE IF NOT EXISTS tracker_comments (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL, author TEXT NOT NULL, body TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS tracker_comments_task ON tracker_comments(task_id,created_at);
CREATE TABLE IF NOT EXISTS tracker_events (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL, type TEXT NOT NULL, actor TEXT NOT NULL, data TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS tracker_events_task ON tracker_events(task_id,created_at);
CREATE TABLE IF NOT EXISTS tracker_claims (
  task_id TEXT PRIMARY KEY, owner TEXT NOT NULL, expires_at TEXT NOT NULL, heartbeat_at TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS task_attempts (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL, attempt_no INTEGER NOT NULL,
  agent_id TEXT NOT NULL DEFAULT '', worker TEXT NOT NULL DEFAULT '', model TEXT NOT NULL DEFAULT '',
  status TEXT NOT NULL, started_at TEXT NOT NULL, finished_at TEXT, branch TEXT NOT NULL DEFAULT '', commit_hash TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS task_attempts_task ON task_attempts(task_id,attempt_no);
CREATE TABLE IF NOT EXISTS attempt_finalizations (
 attempt_id TEXT PRIMARY KEY, task_id TEXT NOT NULL, payload TEXT NOT NULL, result_id TEXT NOT NULL DEFAULT '', completed INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS finalizations_by_task ON attempt_finalizations(task_id,completed);
CREATE TABLE IF NOT EXISTS tracker_meta (
  key TEXT PRIMARY KEY, value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS task_logs (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL, attempt_id TEXT NOT NULL, seq INTEGER NOT NULL,
  level TEXT NOT NULL, kind TEXT NOT NULL, content TEXT NOT NULL, created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS task_logs_attempt ON task_logs(attempt_id,seq);
CREATE TABLE IF NOT EXISTS task_blockers (
  task_id TEXT NOT NULL, kind TEXT NOT NULL, ref_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, resolved_at TEXT, PRIMARY KEY(task_id,kind,ref_id)
);
CREATE TABLE IF NOT EXISTS task_results (
  id TEXT PRIMARY KEY, task_id TEXT NOT NULL, attempt_id TEXT NOT NULL, attempt_no INTEGER NOT NULL,
  content TEXT NOT NULL, verdict TEXT NOT NULL DEFAULT 'pending', feedback TEXT NOT NULL DEFAULT '',
  created_at TEXT NOT NULL, decided_at TEXT, decided_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS task_results_task ON task_results(task_id,created_at DESC);
`)
	if err != nil {
		return err
	}
	_, _ = s.db.Exec(`ALTER TABLE tracker_tasks ADD COLUMN failure_reason TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE tracker_tasks ADD COLUMN failure_at TEXT`)
	_, _ = s.db.Exec(`ALTER TABLE tracker_tasks ADD COLUMN base_commit TEXT NOT NULL DEFAULT ''`)
	_, _ = s.db.Exec(`ALTER TABLE task_results ADD COLUMN feedback TEXT NOT NULL DEFAULT ''`)
	for _, col := range []string{
		`ALTER TABLE tracker_tasks ADD COLUMN revision INTEGER NOT NULL DEFAULT 1`,
		`ALTER TABLE tracker_tasks ADD COLUMN replaces_task_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE tracker_tasks ADD COLUMN cancel_reason TEXT NOT NULL DEFAULT ''`,
	} {
		if _, err := s.db.Exec(col); err != nil && !strings.Contains(err.Error(), "duplicate column name") {
			return err
		}
	}
	// All status writers (including dependency refresh) invalidate old snapshots.
	if _, err := s.db.Exec(`
CREATE TRIGGER IF NOT EXISTS task_status_revision AFTER UPDATE OF status ON tracker_tasks
WHEN OLD.status<>NEW.status BEGIN
 UPDATE tracker_tasks SET revision=revision+1 WHERE id=NEW.id;
END;
CREATE TRIGGER IF NOT EXISTS task_result_revision AFTER INSERT ON task_results BEGIN
 UPDATE tracker_tasks SET revision=revision+1 WHERE id=NEW.task_id;
END;`); err != nil {
		return err
	}
	// Older versions used a dedicated failed status. Keep the failure marker
	// visible, but failed tasks belong to Backlog.
	_, _ = s.db.Exec(`UPDATE tracker_tasks SET status='backlog',
		failure_reason=CASE WHEN failure_reason='' THEN 'failed after retries' ELSE failure_reason END,
		failure_at=COALESCE(failure_at,updated_at)
		WHERE status='failed'`)
	return nil
}

func (s *Service) ensureProject(ctx context.Context, p Project) (Project, error) {
	var existing Project
	var created string
	err := s.db.QueryRowContext(ctx, `SELECT id,key,name,root,created_at FROM tracker_projects WHERE id=?`, p.ID).
		Scan(&existing.ID, &existing.Key, &existing.Name, &existing.Root, &created)
	if err == nil {
		existing.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		return existing, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Project{}, err
	}
	key := p.Key
	for i := 2; ; i++ {
		var one int
		err := s.db.QueryRowContext(ctx, `SELECT 1 FROM tracker_projects WHERE key=?`, key).Scan(&one)
		if errors.Is(err, sql.ErrNoRows) {
			break
		}
		if err != nil {
			return Project{}, err
		}
		key = fmt.Sprintf("%s%d", p.Key, i)
	}
	p.Key = key
	p.CreatedAt = time.Now()
	_, err = s.db.ExecContext(ctx, `INSERT INTO tracker_projects(id,key,name,root,created_at) VALUES(?,?,?,?,?)`,
		p.ID, p.Key, p.Name, p.Root, p.CreatedAt.Format(time.RFC3339Nano))
	return p, err
}

func (s *Service) Create(ctx context.Context, in CreateInput, actor string) (*Task, error) {
	in.Title = strings.TrimSpace(in.Title)
	if in.Title == "" {
		return nil, fmt.Errorf("task title is required")
	}
	if in.Description == "" {
		in.Description = in.Title
	}
	if in.Complexity < 1 {
		in.Complexity = 3
	}
	if in.Complexity > 5 {
		in.Complexity = 5
	}
	if in.Priority < 1 {
		in.Priority = 3
	}
	if in.Priority > 5 {
		in.Priority = 5
	}
	if in.Status == "" {
		in.Status = StatusBacklog
	}
	if !validStatus(in.Status) {
		return nil, fmt.Errorf("unknown task status %q", in.Status)
	}
	in.DependsOn = cleanIDs(in.DependsOn)
	in.ParentID = strings.TrimSpace(in.ParentID)
	if in.CreatedBy == "" {
		in.CreatedBy = actor
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var num int
	if err := tx.QueryRowContext(ctx, `SELECT COALESCE(MAX(number),0)+1 FROM tracker_tasks WHERE project_id=?`, s.project.ID).Scan(&num); err != nil {
		return nil, err
	}
	id := fmt.Sprintf("%s-%d", s.project.Key, num)
	now := time.Now()
	var readyAt any
	if in.Status == StatusReady {
		readyAt = now.Format(time.RFC3339Nano)
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO tracker_tasks(
		id,project_id,number,title,description,context,requirements,constraints,verification,out_of_scope,complexity,complexity_reason,priority,status,component,labels,epic,kind,parent_id,depends_on,write_scope,acceptance,created_by,origin_session_id,assignee,run_id,batch_id,worker_id,base_commit,created_at,updated_at,ready_at,replaces_task_id)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		id, s.project.ID, num, in.Title, in.Description, in.Context, jsonList(in.Requirements), jsonList(in.Constraints), jsonList(in.Verification), jsonList(in.OutOfScope), in.Complexity, in.ComplexityReason, in.Priority, string(in.Status), in.Component,
		jsonList(in.Labels), in.Epic, kindDefault(in.Kind), in.ParentID, jsonList(in.DependsOn), jsonList(in.WriteScope), jsonList(in.Acceptance),
		in.CreatedBy, in.OriginSessionID, in.Assignee, in.RunID, in.BatchID, in.WorkerID, in.BaseCommit, now.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano), readyAt, strings.TrimSpace(in.ReplacesTaskID))
	if err != nil {
		return nil, err
	}
	if err := insertEventTx(ctx, tx, id, "created", actor, string(in.Status)); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	task, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if task.Status == StatusReady {
		_ = s.RefreshDependencyBlockers(ctx, id)
		task, _ = s.Get(ctx, id)
	}
	return task, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Task, error) {
	row := s.db.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tracker_tasks WHERE id=? AND project_id=?`, id, s.project.ID)
	t, err := scanTask(row)
	if err != nil {
		return nil, err
	}
	t.Blockers, _ = s.Blockers(ctx, id)
	t.AllowedTransitions = AllowedTransitions(t.Status)
	return t, nil
}

// AllowedTransitions lists statuses a user/UI may move a task to. Queue-owned
// claim/in-progress transitions are intentionally excluded; the API still
// validates every transition conditionally on the current revision.
func AllowedTransitions(status TaskStatus) []TaskStatus {
	order := []TaskStatus{StatusBacklog, StatusReady, StatusClaimed, StatusInProgress, StatusNeedsPlanning, StatusReview, StatusBlocked, StatusDone, StatusCancelled}
	out := make([]TaskStatus, 0, 4)
	for _, to := range order {
		if to == StatusClaimed || to == status || !canTransition(status, to) {
			continue
		}
		out = append(out, to)
	}
	return out
}

func (s *Service) CountOpen(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM tracker_tasks WHERE project_id=? AND status NOT IN (?,?)`,
		s.project.ID, string(StatusDone), string(StatusCancelled)).Scan(&n)
	return n, err
}

func (s *Service) List(ctx context.Context, f Filter) ([]Task, error) {
	var where []string
	var args []any
	where = append(where, "project_id=?")
	args = append(args, s.project.ID)
	if len(f.Status) > 0 {
		ph := make([]string, len(f.Status))
		for i, st := range f.Status {
			ph[i] = "?"
			args = append(args, string(st))
		}
		where = append(where, "status IN ("+strings.Join(ph, ",")+")")
	}
	if f.Component != "" {
		where = append(where, "component=?")
		args = append(args, f.Component)
	}
	if f.Label != "" {
		where = append(where, "labels LIKE ?")
		args = append(args, `%"`+f.Label+`"%`)
	}
	if f.Epic != "" {
		where = append(where, "epic=?")
		args = append(args, f.Epic)
	}
	if f.Assignee != "" {
		where = append(where, "assignee=?")
		args = append(args, f.Assignee)
	}
	if f.Search != "" {
		q := "%" + f.Search + "%"
		where = append(where, "(title LIKE ? OR description LIKE ? OR context LIKE ?)")
		args = append(args, q, q, q)
	}
	if len(f.Complexity) > 0 {
		ph := make([]string, len(f.Complexity))
		for i, v := range f.Complexity {
			ph[i] = "?"
			args = append(args, v)
		}
		where = append(where, "complexity IN ("+strings.Join(ph, ",")+")")
	}
	if len(f.Priority) > 0 {
		ph := make([]string, len(f.Priority))
		for i, v := range f.Priority {
			ph[i] = "?"
			args = append(args, v)
		}
		where = append(where, "priority IN ("+strings.Join(ph, ",")+")")
	}
	limit := f.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}
	args = append(args, limit, max(0, f.Offset))
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tracker_tasks WHERE `+
		strings.Join(where, " AND ")+` ORDER BY priority DESC, created_at ASC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	s.attachBlockers(ctx, out)
	for i := range out {
		out[i].AllowedTransitions = AllowedTransitions(out[i].Status)
	}
	return out, nil
}

func cleanIDs(items []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" || seen[item] {
			continue
		}
		seen[item] = true
		out = append(out, item)
	}
	return out
}

func (s *Service) Update(ctx context.Context, id string, in CreateInput, actor string) (*Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(in.Title) == "" {
		in.Title = t.Title
	}
	if in.Complexity < 1 || in.Complexity > 5 {
		in.Complexity = t.Complexity
	}
	if in.Priority < 1 || in.Priority > 5 {
		in.Priority = t.Priority
	}
	in.DependsOn = cleanIDs(in.DependsOn)
	in.ParentID = strings.TrimSpace(in.ParentID)
	if in.ParentID == id {
		return nil, fmt.Errorf("task %s cannot be its own parent", id)
	}
	for _, dep := range in.DependsOn {
		if dep == id {
			return nil, fmt.Errorf("task %s cannot depend on itself", id)
		}
	}
	if in.Status != "" && in.Status != t.Status && !canTransition(t.Status, in.Status) {
		return nil, fmt.Errorf("cannot move %s from %s to %s", id, t.Status, in.Status)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE tracker_tasks SET title=?,description=?,context=?,requirements=?,constraints=?,verification=?,out_of_scope=?,complexity=?,complexity_reason=?,priority=?,
		component=?,labels=?,epic=?,kind=?,parent_id=?,depends_on=?,write_scope=?,acceptance=?,assignee=CASE WHEN ?<>'' THEN ? ELSE assignee END,
		worker_id=CASE WHEN ?<>'' THEN ? ELSE worker_id END,updated_at=? WHERE id=? AND project_id=?`,
		in.Title, in.Description, in.Context, jsonList(in.Requirements), jsonList(in.Constraints), jsonList(in.Verification), jsonList(in.OutOfScope), in.Complexity, in.ComplexityReason, in.Priority, in.Component,
		jsonList(in.Labels), in.Epic, kindDefault(in.Kind), in.ParentID, jsonList(in.DependsOn), jsonList(in.WriteScope), jsonList(in.Acceptance),
		in.Assignee, in.Assignee, in.WorkerID, in.WorkerID, time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	if err != nil {
		return nil, err
	}
	_ = s.addEvent(ctx, id, "updated", actor, "")
	if in.Status != "" && in.Status != t.Status {
		return s.Transition(ctx, id, in.Status, actor)
	}
	_ = s.RefreshDependencyBlockers(ctx, id)
	return s.Get(ctx, id)
}

func (s *Service) Transition(ctx context.Context, id string, to TaskStatus, actor string) (*Task, error) {
	return s.TransitionAt(ctx, id, 0, to, actor, "")
}

var ErrConflict = errors.New("task or result changed; refresh before retrying")

func requireOne(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrConflict
	}
	return nil
}

// TransitionAt binds a decision to the version shown to the reviewer.
// Zero is reserved for callers that request the current version.
func (s *Service) TransitionAt(ctx context.Context, id string, revision int64, to TaskStatus, actor, feedback string) (*Task, error) {
	t, err := s.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if revision != 0 && revision != t.Revision {
		return nil, ErrConflict
	}
	if t.Status == to {
		return t, nil
	}
	if !canTransition(t.Status, to) {
		return nil, fmt.Errorf("cannot move %s from %s to %s", id, t.Status, to)
	}
	now := time.Now()
	var readyAt any
	if to == StatusReady {
		readyAt = now.Format(time.RFC3339Nano)
	}
	assignee := t.Assignee
	if to == StatusReady || to == StatusBacklog {
		assignee = ""
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	release := to != StatusClaimed && to != StatusInProgress
	err = requireOne(tx.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,assignee=?,updated_at=?,ready_at=COALESCE(?,ready_at),
		claim_owner=CASE WHEN ? THEN '' ELSE claim_owner END,claim_until=CASE WHEN ? THEN NULL ELSE claim_until END,
		failure_reason=CASE WHEN ?='ready' THEN '' ELSE failure_reason END,
		failure_at=CASE WHEN ?='ready' THEN NULL ELSE failure_at END,
		cancel_reason=CASE WHEN ?='cancelled' AND ?<>'' THEN ? ELSE cancel_reason END
		WHERE id=? AND project_id=? AND status=? AND revision=?`,
		string(to), assignee, now.Format(time.RFC3339Nano), readyAt, release, release, string(to), string(to), string(to), strings.TrimSpace(feedback), strings.TrimSpace(feedback), id, s.project.ID, t.Status, t.Revision))
	if err != nil {
		return nil, err
	}
	if release {
		if t.Status == StatusInProgress && to != StatusReview {
			if _, err = tx.ExecContext(ctx, `UPDATE task_attempts SET status='cancelled',finished_at=? WHERE task_id=? AND status='running'`, now.Format(time.RFC3339Nano), id); err != nil {
				return nil, err
			}
		}
		if _, err = tx.ExecContext(ctx, `DELETE FROM tracker_claims WHERE task_id=?`, id); err != nil {
			return nil, err
		}
	}
	if t.Status == StatusReview || to == StatusCancelled {
		if err = decideTx(ctx, tx, id, to, actor, strings.TrimSpace(feedback)); err != nil {
			return nil, err
		}
	}
	if err = insertEventTx(ctx, tx, id, "transition", actor, string(t.Status)+" -> "+string(to)); err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, err
	}
	if to == StatusReady {
		_ = s.RefreshDependencyBlockers(ctx, id)
	}
	s.refreshDependents(ctx, id)
	return s.Get(ctx, id)
}

func (s *Service) StartTask(ctx context.Context, id, owner string) error {
	now := time.Now()
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,assignee=?,attempts=attempts+CASE WHEN status='claimed' THEN 0 ELSE 1 END,updated_at=? WHERE id=? AND project_id=?`,
		string(StatusInProgress), owner, now.Format(time.RFC3339Nano), id, s.project.ID)
	if err != nil {
		return err
	}
	return s.addEvent(ctx, id, "started", owner, "")
}

func (s *Service) Delete(ctx context.Context, id string) error {
	t, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if t.Status == StatusClaimed || t.Status == StatusInProgress {
		return fmt.Errorf("task %s is running; cancel it before deleting", id)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id,depends_on FROM tracker_tasks WHERE project_id=? AND id<>?`, s.project.ID, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var otherID, raw string
		if rows.Scan(&otherID, &raw) != nil || raw == "" || raw == "[]" {
			continue
		}
		var deps []string
		if json.Unmarshal([]byte(raw), &deps) != nil {
			continue
		}
		for _, dep := range deps {
			if dep == id {
				rows.Close()
				return fmt.Errorf("task %s is required by %s; remove that dependency first", id, otherID)
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, q := range []string{
		`DELETE FROM attempt_finalizations WHERE task_id=?`,
		`DELETE FROM task_logs WHERE task_id=?`,
		`DELETE FROM task_attempts WHERE task_id=?`,
		`DELETE FROM tracker_comments WHERE task_id=?`,
		`DELETE FROM tracker_events WHERE task_id=?`,
		`DELETE FROM tracker_claims WHERE task_id=?`,
		`DELETE FROM task_blockers WHERE task_id=?`,
		`DELETE FROM task_results WHERE task_id=?`,
		`DELETE FROM tracker_tasks WHERE id=? AND project_id=?`,
	} {
		if q == `DELETE FROM tracker_tasks WHERE id=? AND project_id=?` {
			if _, err := tx.ExecContext(ctx, q, id, s.project.ID); err != nil {
				return err
			}
		} else if _, err := tx.ExecContext(ctx, q, id); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Service) SetExecution(ctx context.Context, id, branch, commit, runID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET branch=?,commit_hash=?,run_id=?,updated_at=? WHERE id=? AND project_id=?`,
		branch, commit, runID, time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	if err != nil {
		return err
	}
	return s.addEvent(ctx, id, "execution", "worker", branch)
}

func (s *Service) AddComment(ctx context.Context, id, author, body string) (*Comment, error) {
	if _, err := s.Get(ctx, id); err != nil {
		return nil, err
	}
	if strings.TrimSpace(body) == "" {
		return nil, fmt.Errorf("comment is empty")
	}
	c := &Comment{ID: domain.NewID("cmt"), TaskID: id, Author: author, Body: body, CreatedAt: time.Now()}
	_, err := s.db.ExecContext(ctx, `INSERT INTO tracker_comments(id,task_id,author,body,created_at) VALUES(?,?,?,?,?)`,
		c.ID, c.TaskID, c.Author, c.Body, c.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	_ = s.addEvent(ctx, id, "comment", author, "")
	return c, nil
}

func (s *Service) Comments(ctx context.Context, id string) ([]Comment, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,author,body,created_at FROM tracker_comments WHERE task_id=? ORDER BY created_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Comment
	for rows.Next() {
		var c Comment
		var created string
		if err := rows.Scan(&c.ID, &c.TaskID, &c.Author, &c.Body, &created); err != nil {
			return nil, err
		}
		c.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) Events(ctx context.Context, id string) ([]Event, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,type,actor,data,created_at FROM tracker_events WHERE task_id=? ORDER BY created_at`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Event
	for rows.Next() {
		var e Event
		var created string
		if err := rows.Scan(&e.ID, &e.TaskID, &e.Type, &e.Actor, &e.Data, &created); err != nil {
			return nil, err
		}
		e.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) ClaimNext(ctx context.Context, owner string, slots []WorkerSlot, lease time.Duration) (*Task, error) {
	return s.ClaimNextIn(ctx, ProjectScope, owner, slots, lease)
}

func scopeRunID(scope ClaimScope) string {
	return strings.TrimPrefix(string(scope), "run:")
}

func (s *Service) ClaimNextIn(ctx context.Context, scope ClaimScope, owner string, slots []WorkerSlot, lease time.Duration) (*Task, error) {
	return s.ClaimNextWithCheck(ctx, scope, owner, slots, lease, nil)
}

// ClaimNextWithCheck lets the queue reject a candidate before any attempt
// counter or claim changes are persisted (for example, a missing model or a
// saturated provider).
func (s *Service) ClaimNextWithCheck(ctx context.Context, scope ClaimScope, owner string, slots []WorkerSlot, lease time.Duration, check func(Task) error) (*Task, error) {
	if lease <= 0 {
		lease = 10 * time.Minute
	}
	if err := s.ExpireClaims(ctx); err != nil {
		return nil, err
	}
	tasks, err := s.List(ctx, Filter{Status: []TaskStatus{StatusReady}})
	if err != nil {
		return nil, err
	}
	doneDeps, err := s.doneTaskSet(ctx)
	if err != nil {
		return nil, err
	}
	runScope := ""
	if strings.HasPrefix(string(scope), "run:") {
		runScope = scopeRunID(scope)
	}
	for _, t := range tasks {
		if runScope != "" && t.RunID != runScope && t.BatchID != runScope {
			continue
		}
		if !eligible(t, slots) || !depsDone(t.DependsOn, doneDeps) {
			continue
		}
		if check != nil {
			if err := check(t); err != nil {
				continue
			}
		}
		now := time.Now()
		until := now.Add(lease)
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return nil, err
		}
		scopeSQL, scopeArgs := "", []any{}
		if runScope != "" {
			scopeSQL = " AND (run_id=? OR batch_id=?)"
			scopeArgs = append(scopeArgs, runScope, runScope)
		}
		args := append([]any{string(StatusClaimed), owner, owner, until.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano),
			t.ID, s.project.ID, string(StatusReady), t.Revision}, scopeArgs...)
		res, err := tx.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,assignee=?,claim_owner=?,claim_until=?,attempts=attempts+1,updated_at=?
			WHERE id=? AND project_id=? AND status=? AND revision=?`+scopeSQL, args...)
		if err != nil {
			tx.Rollback()
			return nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			tx.Rollback()
			continue
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO tracker_claims(task_id,owner,expires_at,heartbeat_at) VALUES(?,?,?,?)
			ON CONFLICT(task_id) DO UPDATE SET owner=excluded.owner,expires_at=excluded.expires_at,heartbeat_at=excluded.heartbeat_at`,
			t.ID, owner, until.Format(time.RFC3339Nano), now.Format(time.RFC3339Nano))
		if err == nil {
			err = insertEventTx(ctx, tx, t.ID, "claimed", owner, "")
		}
		if err != nil {
			tx.Rollback()
			return nil, err
		}
		claimed, err := scanTask(tx.QueryRowContext(ctx, `SELECT `+taskColumns+` FROM tracker_tasks WHERE id=?`, t.ID))
		if err != nil {
			tx.Rollback()
			return nil, err
		}
		if err = tx.Commit(); err != nil {
			return nil, err
		}
		return claimed, nil
	}
	return nil, nil
}

func (s *Service) Heartbeat(ctx context.Context, id, owner string, revision int64, lease time.Duration) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	until := time.Now().Add(lease).Format(time.RFC3339Nano)
	now := time.Now().Format(time.RFC3339Nano)
	if err = requireOne(tx.ExecContext(ctx, `UPDATE tracker_claims SET expires_at=?,heartbeat_at=? WHERE task_id=? AND owner=? AND julianday(expires_at)>julianday(?)`,
		until, now, id, owner, now)); err != nil {
		return err
	}
	if err = requireOne(tx.ExecContext(ctx, `UPDATE tracker_tasks SET claim_until=? WHERE id=? AND project_id=? AND revision=? AND claim_owner=?`, until, id, s.project.ID, revision, owner)); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *Service) ExpireClaims(ctx context.Context) error {
	_, err := s.interrupt(ctx, true, "lease expired")
	return err
}

func (s *Service) doneTaskSet(ctx context.Context) (map[string]bool, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tracker_tasks WHERE project_id=? AND status=?`, s.project.ID, string(StatusDone))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			out[id] = true
		}
	}
	return out, rows.Err()
}

func (s *Service) RecoverInterrupted(ctx context.Context, reason string) (int, error) {
	return s.interrupt(ctx, false, reason)
}

func (s *Service) interrupt(ctx context.Context, expiredOnly bool, reason string) (int, error) {
	now := time.Now().Format(time.RFC3339Nano)
	if expiredOnly {
		var found int
		err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM tracker_claims c JOIN tracker_tasks t ON t.id=c.task_id WHERE t.project_id=? AND julianday(c.expires_at)<=julianday(?))`, s.project.ID, now).Scan(&found)
		if err != nil || found == 0 {
			return 0, err
		}
	}
	if err := s.recoverCommits(ctx, expiredOnly); err != nil {
		return 0, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `UPDATE tracker_tasks SET status='ready',assignee='',claim_owner='',claim_until=NULL,updated_at=?,ready_at=?
		WHERE project_id=? AND status IN ('claimed','in_progress')
		AND (NOT ? OR EXISTS(SELECT 1 FROM tracker_claims c WHERE c.task_id=tracker_tasks.id AND julianday(c.expires_at)<=julianday(?)))
		RETURNING id`, now, now, s.project.ID, expiredOnly, now)
	if err != nil {
		return 0, err
	}
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		return 0, err
	}
	typ := "recovered"
	if expiredOnly {
		typ = "lease_expired"
	}
	logs := map[string]string{}
	for _, id := range ids {
		var attemptID string
		err = tx.QueryRowContext(ctx, `UPDATE task_attempts SET status='interrupted',finished_at=? WHERE task_id=? AND status='running' RETURNING id`, now, id).Scan(&attemptID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return 0, err
		}
		logs[id] = attemptID
		if _, err = tx.ExecContext(ctx, `DELETE FROM tracker_claims WHERE task_id=?`, id); err != nil {
			return 0, err
		}
		if err = insertEventTx(ctx, tx, id, typ, "queue", reason); err != nil {
			return 0, err
		}
	}
	if err = tx.Commit(); err != nil {
		return 0, err
	}
	for _, id := range ids {
		if attemptID := logs[id]; attemptID != "" {
			s.Log(ctx, id, attemptID, "warn", "system", "Attempt interrupted: "+reason)
		}
		_ = s.RefreshDependencyBlockers(ctx, id)
	}
	return len(ids), nil
}

func (s *Service) SetMeta(ctx context.Context, key, value string) {
	_, _ = s.db.ExecContext(ctx, `INSERT INTO tracker_meta(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
}

func (s *Service) Meta(ctx context.Context, key string) string {
	var v string
	_ = s.db.QueryRowContext(ctx, `SELECT value FROM tracker_meta WHERE key=?`, key).Scan(&v)
	return v
}

func (s *Service) SetQueueRunning(ctx context.Context, running bool) {
	v := "0"
	if running {
		v = "1"
	}
	s.SetMeta(ctx, "queue_running", v)
}

func (s *Service) QueueRunning(ctx context.Context) bool {
	return s.Meta(ctx, "queue_running") == "1"
}

func (s *Service) SetDependencies(ctx context.Context, id string, deps []string, actor string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET depends_on=?,updated_at=? WHERE id=? AND project_id=?`,
		jsonList(deps), time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	if err != nil {
		return err
	}
	if err := s.addEvent(ctx, id, "dependencies", actor, strings.Join(deps, ",")); err != nil {
		return err
	}
	return s.RefreshDependencyBlockers(ctx, id)
}

func (s *Service) AssignBatch(ctx context.Context, ids []string, batchID string) error {
	now := time.Now().Format(time.RFC3339Nano)
	for _, id := range ids {
		_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET batch_id=?,run_id=CASE WHEN run_id='' THEN ? ELSE run_id END,status=?,updated_at=?,ready_at=COALESCE(ready_at,?) WHERE id=? AND project_id=? AND (run_id='' OR run_id=?)`,
			batchID, batchID, string(StatusReady), now, now, id, s.project.ID, batchID)
		if err != nil {
			return err
		}
		_ = s.addEvent(ctx, id, "batch_assigned", "conclave", batchID)
		if err := s.RefreshDependencyBlockers(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ByBatch(ctx context.Context, batchID string) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+taskColumns+` FROM tracker_tasks WHERE project_id=? AND batch_id=? ORDER BY priority DESC,created_at`, s.project.ID, batchID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Task
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

// FailToBacklog stores the failure marker and returns the task to Backlog. The
// checkpoint/worktree is intentionally left in place so an explicit retry can
// continue from the same point.
func (s *Service) FailToBacklog(ctx context.Context, id, actor, reason string) error {
	now := time.Now().Format(time.RFC3339Nano)
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,failure_reason=?,failure_at=?,assignee='',updated_at=? WHERE id=? AND project_id=?`,
		string(StatusBacklog), reason, now, now, id, s.project.ID)
	if err != nil {
		return err
	}
	_, _ = s.db.ExecContext(ctx, `DELETE FROM tracker_claims WHERE task_id=?`, id)
	return s.addEvent(ctx, id, "failed", actor, reason)
}

func (s *Service) SetTaskStatus(ctx context.Context, id string, status TaskStatus, actor string) error {
	_, err := s.Transition(ctx, id, status, actor)
	return err
}

func (s *Service) StartAttempt(ctx context.Context, taskID string, attemptNo int, agentID, worker, model string) (*Attempt, error) {
	a := &Attempt{ID: domain.NewID("att"), TaskID: taskID, AttemptNo: attemptNo, AgentID: agentID, Worker: worker, Model: model, Status: "running", StartedAt: time.Now()}
	err := requireOne(s.db.ExecContext(ctx, `INSERT INTO task_attempts(id,task_id,attempt_no,agent_id,worker,model,status,started_at)
		SELECT ?,?,?,?,?,?,?,? FROM tracker_tasks WHERE id=? AND project_id=?
		AND NOT EXISTS (SELECT 1 FROM task_attempts WHERE task_id=? AND status='running')
		AND ((claim_owner='' AND status IN ('ready','in_progress')) OR (claim_owner=? AND attempts=? AND status='in_progress'))`,
		a.ID, a.TaskID, a.AttemptNo, a.AgentID, a.Worker, a.Model, a.Status, a.StartedAt.Format(time.RFC3339Nano), taskID, s.project.ID, taskID, worker, attemptNo))
	if err != nil {
		return nil, err
	}
	return a, nil
}

func (s *Service) FinishAttempt(ctx context.Context, attemptID, status, branch, commit string) {
	_, _ = s.db.ExecContext(ctx, `UPDATE task_attempts SET status=?,finished_at=?,branch=?,commit_hash=? WHERE id=? AND status='running'`,
		status, time.Now().Format(time.RFC3339Nano), branch, commit, attemptID)
}

func (s *Service) Log(ctx context.Context, taskID, attemptID, level, kind, content string) {
	if len(content) > 200_000 {
		content = content[:200_000] + "\n…[truncated]"
	}
	var seq int
	_ = s.db.QueryRowContext(ctx, `SELECT COALESCE(MAX(seq),0)+1 FROM task_logs WHERE attempt_id=?`, attemptID).Scan(&seq)
	_, _ = s.db.ExecContext(ctx, `INSERT INTO task_logs(id,task_id,attempt_id,seq,level,kind,content,created_at) VALUES(?,?,?,?,?,?,?,?)`,
		domain.NewID("log"), taskID, attemptID, seq, level, kind, content, time.Now().Format(time.RFC3339Nano))
}

func (s *Service) Attempts(ctx context.Context, taskID string) ([]Attempt, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,attempt_no,agent_id,worker,model,status,started_at,finished_at,branch,commit_hash FROM task_attempts WHERE task_id=? ORDER BY attempt_no`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Attempt
	for rows.Next() {
		var a Attempt
		var started string
		var finished sql.NullString
		if err := rows.Scan(&a.ID, &a.TaskID, &a.AttemptNo, &a.AgentID, &a.Worker, &a.Model, &a.Status, &started, &finished, &a.Branch, &a.Commit); err != nil {
			return nil, err
		}
		a.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		if finished.Valid {
			a.FinishedAt, _ = time.Parse(time.RFC3339Nano, finished.String)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

func (s *Service) Logs(ctx context.Context, taskID, attemptID string) ([]LogEntry, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,attempt_id,seq,level,kind,content,created_at FROM task_logs WHERE task_id=? AND attempt_id=? ORDER BY seq`, taskID, attemptID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []LogEntry
	for rows.Next() {
		var l LogEntry
		var created string
		if err := rows.Scan(&l.ID, &l.TaskID, &l.AttemptID, &l.Seq, &l.Level, &l.Kind, &l.Content, &created); err != nil {
			return nil, err
		}
		l.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		out = append(out, l)
	}
	return out, rows.Err()
}

func validStatus(status TaskStatus) bool {
	switch status {
	case StatusBacklog, StatusReady, StatusClaimed, StatusInProgress, StatusNeedsPlanning,
		StatusReview, StatusDone, StatusBlocked, StatusCancelled:
		return true
	default:
		return false
	}
}

func canTransition(from, to TaskStatus) bool {
	if from == to {
		return true
	}
	switch from {
	case StatusBacklog:
		return to == StatusReady || to == StatusCancelled
	case StatusReady:
		return to == StatusClaimed || to == StatusBacklog || to == StatusBlocked || to == StatusCancelled || to == StatusNeedsPlanning
	case StatusClaimed:
		return to == StatusInProgress || to == StatusReady || to == StatusBlocked || to == StatusCancelled
	case StatusInProgress:
		return to == StatusReview || to == StatusBlocked || to == StatusCancelled || to == StatusReady || to == StatusBacklog || to == StatusNeedsPlanning
	case StatusReview:
		return to == StatusDone || to == StatusReady || to == StatusBlocked || to == StatusCancelled
	case StatusNeedsPlanning:
		return to == StatusReady || to == StatusBacklog || to == StatusDone || to == StatusBlocked || to == StatusCancelled
	case StatusBlocked:
		return to == StatusReady || to == StatusBacklog || to == StatusCancelled
	case StatusDone, StatusCancelled:
		return to == StatusReady
	}
	return false
}

func eligible(t Task, slots []WorkerSlot) bool {
	if len(slots) == 0 {
		return true
	}
	for _, w := range slots {
		if t.WorkerID != "" && t.WorkerID != w.ID {
			continue
		}
		if len(w.Complexities) > 0 {
			ok := false
			for _, c := range w.Complexities {
				if c == t.Complexity {
					ok = true
					break
				}
			}
			if !ok {
				continue
			}
		}
		if len(w.Labels) > 0 && len(t.Labels) > 0 {
			ok := false
			for _, l := range t.Labels {
				for _, wl := range w.Labels {
					if l == wl {
						ok = true
					}
				}
			}
			if !ok {
				continue
			}
		}
		return true
	}
	return false
}

func depsDone(deps []string, done map[string]bool) bool {
	for _, d := range deps {
		if !done[d] {
			return false
		}
	}
	return true
}

func (s *Service) addEvent(ctx context.Context, taskID, typ, actor, data string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO tracker_events(id,task_id,type,actor,data,created_at) VALUES(?,?,?,?,?,?)`,
		domain.NewID("evt"), taskID, typ, actor, data, time.Now().Format(time.RFC3339Nano))
	return err
}

func insertEventTx(ctx context.Context, tx *sql.Tx, taskID, typ, actor, data string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO tracker_events(id,task_id,type,actor,data,created_at) VALUES(?,?,?,?,?,?)`,
		domain.NewID("evt"), taskID, typ, actor, data, time.Now().Format(time.RFC3339Nano))
	return err
}

func (s *Service) Blockers(ctx context.Context, taskID string) ([]Blocker, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT task_id,kind,ref_id,reason,created_at,resolved_at FROM task_blockers WHERE task_id=? ORDER BY created_at`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Blocker
	for rows.Next() {
		var b Blocker
		var created string
		var resolved sql.NullString
		if err := rows.Scan(&b.TaskID, &b.Kind, &b.RefID, &b.Reason, &created, &resolved); err != nil {
			return nil, err
		}
		b.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		if resolved.Valid {
			v, _ := time.Parse(time.RFC3339Nano, resolved.String)
			b.ResolvedAt = &v
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s *Service) attachBlockers(ctx context.Context, tasks []Task) {
	if len(tasks) == 0 {
		return
	}
	rows, err := s.db.QueryContext(ctx, `SELECT task_id,kind,ref_id,reason,created_at FROM task_blockers WHERE resolved_at IS NULL ORDER BY created_at`)
	if err != nil {
		return
	}
	defer rows.Close()
	byTask := map[string][]Blocker{}
	for rows.Next() {
		var b Blocker
		var created string
		if rows.Scan(&b.TaskID, &b.Kind, &b.RefID, &b.Reason, &created) == nil {
			b.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
			byTask[b.TaskID] = append(byTask[b.TaskID], b)
		}
	}
	for i := range tasks {
		tasks[i].Blockers = byTask[tasks[i].ID]
	}
}

// RefreshDependencyBlockers reconciles dependency blockers for one task. Tasks
// waiting on unfinished dependencies are moved to Blocked; when all blockers
// are resolved the task returns to Ready.
func (s *Service) RefreshDependencyBlockers(ctx context.Context, taskID string) error {
	t, err := s.Get(ctx, taskID)
	if err != nil {
		return err
	}
	now := time.Now().Format(time.RFC3339Nano)
	var dependencyBlockers int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_blockers WHERE task_id=? AND kind='dependency' AND resolved_at IS NULL`, taskID).Scan(&dependencyBlockers)
	deps := map[string]bool{}
	for _, dep := range t.DependsOn {
		deps[dep] = true
		depTask, err := s.Get(ctx, dep)
		if err == nil && depTask.Status == StatusDone {
			_, _ = s.db.ExecContext(ctx, `UPDATE task_blockers SET resolved_at=? WHERE task_id=? AND kind='dependency' AND ref_id=? AND resolved_at IS NULL`, now, taskID, dep)
			continue
		}
		reason := "waiting for dependency " + dep
		if err == nil && depTask != nil {
			reason = "waiting for " + dep + ": " + depTask.Title
		}
		_, _ = s.db.ExecContext(ctx, `INSERT INTO task_blockers(task_id,kind,ref_id,reason,created_at) VALUES(?, 'dependency', ?, ?, ?)
			ON CONFLICT(task_id,kind,ref_id) DO UPDATE SET reason=excluded.reason,resolved_at=NULL`, taskID, dep, reason, now)
	}
	// Remove dependency blockers for dependencies that were removed from the task.
	rows, _ := s.db.QueryContext(ctx, `SELECT ref_id FROM task_blockers WHERE task_id=? AND kind='dependency' AND resolved_at IS NULL`, taskID)
	if rows != nil {
		var stale []string
		for rows.Next() {
			var ref string
			if rows.Scan(&ref) == nil && !deps[ref] {
				stale = append(stale, ref)
			}
		}
		rows.Close()
		for _, ref := range stale {
			_, _ = s.db.ExecContext(ctx, `DELETE FROM task_blockers WHERE task_id=? AND kind='dependency' AND ref_id=?`, taskID, ref)
		}
	}
	var unresolved int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_blockers WHERE task_id=? AND resolved_at IS NULL`, taskID).Scan(&unresolved)
	if unresolved > 0 {
		if t.Status == StatusReady {
			_, _ = s.db.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,assignee='',claim_owner='',claim_until=NULL,updated_at=? WHERE id=? AND project_id=?`, string(StatusBlocked), now, taskID, s.project.ID)
			_, _ = s.db.ExecContext(ctx, `DELETE FROM tracker_claims WHERE task_id=?`, taskID)
			_ = s.addEvent(ctx, taskID, "blocked", "queue", "waiting for dependencies")
			s.publishBoard("task blocked by dependency: " + taskID)
		}
	} else if t.Status == StatusBlocked && (len(t.DependsOn) > 0 || dependencyBlockers > 0) {
		_, _ = s.db.ExecContext(ctx, `UPDATE tracker_tasks SET status=?,updated_at=? WHERE id=? AND project_id=?`, string(StatusReady), now, taskID, s.project.ID)
		_ = s.addEvent(ctx, taskID, "unblocked", "queue", "dependencies satisfied")
		s.publishBoard("task unblocked: " + taskID)
	}
	return nil
}

func (s *Service) RefreshAllDependencyBlockers(ctx context.Context) error {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM tracker_tasks
		WHERE project_id=? AND status IN (?,?) AND depends_on NOT IN ('', '[]')`,
		s.project.ID, string(StatusReady), string(StatusBlocked))
	if err != nil {
		return err
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, id := range ids {
		if err := s.RefreshDependencyBlockers(ctx, id); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) refreshDependents(ctx context.Context, taskID string) {
	tasks, err := s.List(ctx, Filter{Limit: 1000})
	if err != nil {
		return
	}
	for _, t := range tasks {
		for _, dep := range t.DependsOn {
			if dep == taskID {
				_ = s.RefreshDependencyBlockers(ctx, t.ID)
				break
			}
		}
	}
}

func (s *Service) publishBoard(text string) {
	if s.bus == nil {
		return
	}
	s.bus.Publish(domain.Event{Type: "board.changed", Text: text, Time: time.Now()})
}

func (s *Service) SaveResult(ctx context.Context, taskID, attemptID string, attemptNo int, content string) (*Result, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		content = "No assistant summary recorded."
	}
	now := time.Now()
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if _, err = tx.ExecContext(ctx, `UPDATE task_results SET verdict='superseded',decided_at=?,decided_by='superseded' WHERE task_id=? AND verdict='pending'`, now.Format(time.RFC3339Nano), taskID); err != nil {
		return nil, err
	}
	res := &Result{ID: domain.NewID("res"), TaskID: taskID, AttemptID: attemptID, AttemptNo: attemptNo, Content: content, Verdict: "pending", CreatedAt: now}
	_, err = tx.ExecContext(ctx, `INSERT INTO task_results(id,task_id,attempt_id,attempt_no,content,verdict,created_at) VALUES(?,?,?,?,?,?,?)`,
		res.ID, res.TaskID, res.AttemptID, res.AttemptNo, res.Content, res.Verdict, now.Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

func (s *Service) Results(ctx context.Context, taskID string) ([]Result, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,attempt_id,attempt_no,content,verdict,feedback,created_at,decided_at,decided_by
		FROM task_results WHERE task_id=? ORDER BY created_at DESC, rowid DESC`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Result
	for rows.Next() {
		var r Result
		var created string
		var decided sql.NullString
		if err := rows.Scan(&r.ID, &r.TaskID, &r.AttemptID, &r.AttemptNo, &r.Content, &r.Verdict, &r.Feedback, &created, &decided, &r.DecidedBy); err != nil {
			return nil, err
		}
		r.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
		if decided.Valid {
			v, _ := time.Parse(time.RFC3339Nano, decided.String)
			r.DecidedAt = &v
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func decideTx(ctx context.Context, tx *sql.Tx, taskID string, to TaskStatus, actor, feedback string) error {
	now := time.Now().Format(time.RFC3339Nano)
	verdict := "rejected"
	switch to {
	case StatusDone:
		verdict = "approved"
	case StatusCancelled:
		verdict = "cancelled"
	}
	var id string
	var n int
	if err := tx.QueryRowContext(ctx, `SELECT count(*),coalesce(max(id),'') FROM task_results WHERE task_id=? AND verdict='pending'`, taskID).Scan(&n, &id); err != nil {
		return err
	}
	if n > 1 {
		return ErrConflict
	}
	if n == 1 {
		if err := requireOne(tx.ExecContext(ctx, `UPDATE task_results SET verdict=?,decided_at=?,decided_by=?,
			feedback=CASE WHEN ?<>'' THEN ? ELSE feedback END WHERE id=? AND verdict='pending'`, verdict, now, actor, feedback, feedback, id)); err != nil {
			return err
		}
		if err := insertEventTx(ctx, tx, taskID, "result."+verdict, actor, id); err != nil {
			return err
		}
	}
	if feedback != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO tracker_comments(id,task_id,author,body,created_at) VALUES(?,?,?,?,?)`, domain.NewID("cmt"), taskID, actor, feedback, now); err != nil {
			return err
		}
		if to == StatusReady {
			note := "Review feedback from " + actor + ":\n" + feedback
			_, err := tx.ExecContext(ctx, `UPDATE tracker_tasks SET context=CASE WHEN trim(context)='' THEN ? ELSE context || char(10) || char(10) || ? END WHERE id=?`, note, note, taskID)
			return err
		}
	}
	return nil
}

func (s *Service) SetPendingResultFeedback(ctx context.Context, taskID, feedback string) {
	if strings.TrimSpace(feedback) == "" {
		return
	}
	_, _ = s.db.ExecContext(ctx, `UPDATE task_results SET feedback=? WHERE task_id=? AND verdict='pending'`, feedback, taskID)
}

func (s *Service) backfillResults() {
	rows, err := s.db.QueryContext(context.Background(), `SELECT id FROM tracker_tasks WHERE project_id=? AND status=? AND NOT EXISTS (SELECT 1 FROM task_results r WHERE r.task_id=tracker_tasks.id)`,
		s.project.ID, string(StatusReview))
	if err != nil {
		return
	}
	var ids []string
	for rows.Next() {
		var id string
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	for _, taskID := range ids {
		var attemptID string
		var attemptNo int
		_ = s.db.QueryRowContext(context.Background(), `SELECT id,attempt_no FROM task_attempts WHERE task_id=? AND status='review' ORDER BY attempt_no DESC LIMIT 1`, taskID).Scan(&attemptID, &attemptNo)
		if attemptID == "" {
			continue
		}
		var content string
		_ = s.db.QueryRowContext(context.Background(), `SELECT content FROM task_logs WHERE task_id=? AND attempt_id=? AND kind='assistant' ORDER BY seq DESC LIMIT 1`, taskID, attemptID).Scan(&content)
		if strings.TrimSpace(content) == "" {
			continue
		}
		_, _ = s.SaveResult(context.Background(), taskID, attemptID, attemptNo, content)
	}
}

const taskColumns = `id,project_id,number,title,description,context,requirements,constraints,verification,out_of_scope,complexity,complexity_reason,priority,status,component,labels,epic,kind,parent_id,depends_on,write_scope,acceptance,created_by,origin_session_id,assignee,run_id,batch_id,worker_id,attempts,branch,base_commit,commit_hash,verify_status,verify_output,claim_owner,claim_until,failure_reason,failure_at,created_at,updated_at,ready_at,revision,replaces_task_id,cancel_reason`

type scanner interface {
	Scan(dest ...any) error
}

func scanTask(row scanner) (*Task, error) {
	var t Task
	var labels, deps, scope, acceptance, requirements, constraints, verification, outOfScope string
	var created, updated string
	var claimUntil, readyAt, failureAt sql.NullString
	err := row.Scan(&t.ID, &t.ProjectID, &t.Number, &t.Title, &t.Description, &t.Context, &requirements, &constraints, &verification, &outOfScope, &t.Complexity, &t.ComplexityReason, &t.Priority,
		&t.Status, &t.Component, &labels, &t.Epic, &t.Kind, &t.ParentID, &deps, &scope, &acceptance, &t.CreatedBy, &t.OriginSessionID, &t.Assignee,
		&t.RunID, &t.BatchID, &t.WorkerID, &t.Attempts, &t.Branch, &t.BaseCommit, &t.Commit, &t.VerifyStatus, &t.VerifyOutput, &t.ClaimOwner, &claimUntil, &t.FailureReason, &failureAt, &created, &updated, &readyAt, &t.Revision, &t.ReplacesTaskID, &t.CancelReason)
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(requirements), &t.Requirements)
	_ = json.Unmarshal([]byte(constraints), &t.Constraints)
	_ = json.Unmarshal([]byte(verification), &t.Verification)
	_ = json.Unmarshal([]byte(outOfScope), &t.OutOfScope)
	_ = json.Unmarshal([]byte(labels), &t.Labels)
	_ = json.Unmarshal([]byte(deps), &t.DependsOn)
	_ = json.Unmarshal([]byte(scope), &t.WriteScope)
	_ = json.Unmarshal([]byte(acceptance), &t.Acceptance)
	t.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	t.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updated)
	if claimUntil.Valid {
		v, _ := time.Parse(time.RFC3339Nano, claimUntil.String)
		t.ClaimUntil = &v
	}
	if readyAt.Valid {
		v, _ := time.Parse(time.RFC3339Nano, readyAt.String)
		t.ReadyAt = &v
	}
	if failureAt.Valid {
		v, _ := time.Parse(time.RFC3339Nano, failureAt.String)
		t.FailureAt = &v
	}
	return &t, nil
}

func jsonList(v []string) string {
	if v == nil {
		return "[]"
	}
	b, _ := json.Marshal(v)
	return string(b)
}

func kindDefault(k string) string {
	if k == "" {
		return "work"
	}
	return k
}

func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (s *Service) SetBatchID(ctx context.Context, id, batchID, runID string) error {
	// Do not steal a task from another run; explicit orphan adoption uses
	// AdoptRunMembership.
	res, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET batch_id=?,run_id=?,updated_at=? WHERE id=? AND project_id=? AND (run_id='' OR run_id=?)`,
		batchID, runID, time.Now().Format(time.RFC3339Nano), id, s.project.ID, runID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

// AdoptRunMembership is the explicit owner-confirmed way to attach an
// unowned task to a run. It never moves a task that belongs to another run.
func (s *Service) AdoptRunMembership(ctx context.Context, id, runID string) error {
	res, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET batch_id=?,run_id=?,updated_at=? WHERE id=? AND project_id=? AND run_id='' AND batch_id=''`,
		runID, runID, time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrConflict
	}
	return nil
}

func (s *Service) SetBaseCommit(ctx context.Context, id, commit string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET base_commit=?,updated_at=? WHERE id=? AND project_id=?`,
		commit, time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	return err
}

func (s *Service) SetVerification(ctx context.Context, id, status, output string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET verify_status=?,verify_output=?,updated_at=? WHERE id=? AND project_id=?`,
		status, output, time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	return err
}

func (s *Service) SetContext(ctx context.Context, id, contextText string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE tracker_tasks SET context=?,updated_at=? WHERE id=? AND project_id=?`,
		contextText, time.Now().Format(time.RFC3339Nano), id, s.project.ID)
	return err
}
