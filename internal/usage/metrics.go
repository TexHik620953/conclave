package usage

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

type RunAgg struct {
	RunID               string     `json:"run_id"`
	SessionID           string     `json:"session_id,omitempty"`
	Phase               string     `json:"phase,omitempty"`
	StartedAt           time.Time  `json:"started_at,omitempty"`
	EndedAt             time.Time  `json:"ended_at,omitempty"`
	CalendarMS          int64      `json:"calendar_ms"`
	WorkerMS            int64      `json:"worker_ms"`
	UnionActiveMS       int64      `json:"union_active_ms"`
	WaitMS              int64      `json:"wait_ms"`
	PausedMS            int64      `json:"paused_ms"`
	UnclassifiedMS      int64      `json:"unclassified_ms"`
	UnclassifiedPercent float64    `json:"unclassified_percent"`
	Requests            int        `json:"requests"`
	Retries             int        `json:"retries"`
	TransportRetries    int        `json:"transport_retries"`
	InputTokens         int        `json:"input_tokens"`
	OutputTokens        int        `json:"output_tokens"`
	CachedTokens        int        `json:"cached_tokens"`
	ReasoningTokens     int        `json:"reasoning_tokens"`
	Models              []ModelAgg `json:"models"`
	Tasks               []TaskAgg  `json:"tasks"`
}

type TaskAgg struct {
	TaskID       string       `json:"task_id"`
	Title        string       `json:"title,omitempty"`
	Status       string       `json:"status,omitempty"`
	VerifyStatus string       `json:"verify_status,omitempty"`
	Attempts     []AttemptAgg `json:"attempts"`
}

type AttemptAgg struct {
	AttemptID        string    `json:"attempt_id"`
	AttemptNo        int       `json:"attempt_no,omitempty"`
	AgentID          string    `json:"agent_id,omitempty"`
	Worker           string    `json:"worker,omitempty"`
	Model            string    `json:"model,omitempty"`
	Effort           string    `json:"effort,omitempty"`
	ProfileVersion   string    `json:"profile_version,omitempty"`
	Status           string    `json:"status,omitempty"`
	Outcome          string    `json:"outcome,omitempty"`
	StartedAt        time.Time `json:"started_at,omitempty"`
	FinishedAt       time.Time `json:"finished_at,omitempty"`
	DurationMS       int64     `json:"duration_ms,omitempty"`
	WaitMS           int64     `json:"wait_ms,omitempty"`
	RetryReason      string    `json:"retry_reason,omitempty"`
	Requests         int       `json:"requests"`
	TransportRetries int       `json:"transport_retries,omitempty"`
	InputTokens      int       `json:"input_tokens"`
	OutputTokens     int       `json:"output_tokens"`
	CachedTokens     int       `json:"cached_tokens"`
	ReasoningTokens  int       `json:"reasoning_tokens"`
	Models           []string  `json:"models,omitempty"`
}

type Export struct {
	GeneratedAt time.Time       `json:"generated_at"`
	Totals      ExportTotals    `json:"totals"`
	Models      []ModelAgg      `json:"models"`
	Tools       []ExportToolAgg `json:"tools"`
	Runs        []ExportRun     `json:"runs"`
}

type ExportTotals struct {
	Requests            int     `json:"requests"`
	InputTokens         int     `json:"input_tokens"`
	OutputTokens        int     `json:"output_tokens"`
	CachedTokens        int     `json:"cached_tokens"`
	ReasoningTokens     int     `json:"reasoning_tokens"`
	CalendarMS          int64   `json:"calendar_ms"`
	WorkerMS            int64   `json:"worker_ms"`
	UnionActiveMS       int64   `json:"union_active_ms"`
	UnclassifiedMS      int64   `json:"unclassified_ms"`
	UnclassifiedPercent float64 `json:"unclassified_percent"`
}

type ExportToolAgg struct {
	Name        string `json:"name"`
	Calls       int    `json:"calls"`
	Errors      int    `json:"errors"`
	DurationMS  int64  `json:"duration_ms"`
	InputBytes  int64  `json:"input_bytes"`
	OutputBytes int64  `json:"output_bytes"`
}

type ExportRun struct {
	RunID               string        `json:"run_id"`
	Phase               string        `json:"phase,omitempty"`
	CalendarMS          int64         `json:"calendar_ms"`
	WorkerMS            int64         `json:"worker_ms"`
	UnionActiveMS       int64         `json:"union_active_ms"`
	PausedMS            int64         `json:"paused_ms"`
	WaitMS              int64         `json:"wait_ms"`
	UnclassifiedMS      int64         `json:"unclassified_ms"`
	UnclassifiedPercent float64       `json:"unclassified_percent"`
	Requests            int           `json:"requests"`
	Retries             int           `json:"retries"`
	TransportRetries    int           `json:"transport_retries"`
	InputTokens         int           `json:"input_tokens"`
	OutputTokens        int           `json:"output_tokens"`
	CachedTokens        int           `json:"cached_tokens"`
	ReasoningTokens     int           `json:"reasoning_tokens"`
	Tasks               []ExportTask  `json:"tasks"`
	Models              []ExportModel `json:"models"`
}

type ExportModel struct {
	Provider         string `json:"provider"`
	Model            string `json:"model"`
	Requests         int    `json:"requests"`
	InputTokens      int    `json:"input_tokens"`
	OutputTokens     int    `json:"output_tokens"`
	CachedTokens     int    `json:"cached_tokens"`
	ReasoningTokens  int    `json:"reasoning_tokens"`
	TransportRetries int    `json:"transport_retries"`
	DurationMS       int64  `json:"duration_ms"`
}

type ExportTask struct {
	TaskID   string          `json:"task_id"`
	Status   string          `json:"status,omitempty"`
	Attempts []ExportAttempt `json:"attempts"`
}

type ExportAttempt struct {
	AttemptID        string   `json:"attempt_id"`
	AttemptNo        int      `json:"attempt_no,omitempty"`
	Model            string   `json:"model,omitempty"`
	Effort           string   `json:"effort,omitempty"`
	Outcome          string   `json:"outcome,omitempty"`
	RetryReason      string   `json:"retry_reason,omitempty"`
	DurationMS       int64    `json:"duration_ms,omitempty"`
	WaitMS           int64    `json:"wait_ms,omitempty"`
	Requests         int      `json:"requests"`
	TransportRetries int      `json:"transport_retries,omitempty"`
	InputTokens      int      `json:"input_tokens"`
	OutputTokens     int      `json:"output_tokens"`
	CachedTokens     int      `json:"cached_tokens"`
	ReasoningTokens  int      `json:"reasoning_tokens"`
	Models           []string `json:"models,omitempty"`
}

func (s *Service) migrateMetrics() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS metric_spans (
  id TEXT PRIMARY KEY,
  kind TEXT NOT NULL,
  name TEXT NOT NULL DEFAULT '',
  session_id TEXT NOT NULL DEFAULT '',
  run_id TEXT NOT NULL DEFAULT '',
  pool TEXT NOT NULL DEFAULT '',
  task_id TEXT NOT NULL DEFAULT '',
  attempt_id TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '',
  parent_id TEXT NOT NULL DEFAULT '',
  step INTEGER NOT NULL DEFAULT 0,
  request_id TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL DEFAULT '',
  model TEXT NOT NULL DEFAULT '',
  worker TEXT NOT NULL DEFAULT '',
  effort TEXT NOT NULL DEFAULT '',
  profile TEXT NOT NULL DEFAULT '',
  profile_version TEXT NOT NULL DEFAULT '',
  started_at TEXT NOT NULL DEFAULT '',
  ended_at TEXT NOT NULL DEFAULT '',
  duration_ms INTEGER NOT NULL DEFAULT 0,
  size_before INTEGER NOT NULL DEFAULT 0,
  size_after INTEGER NOT NULL DEFAULT 0,
  result_type TEXT NOT NULL DEFAULT '',
  outcome TEXT NOT NULL DEFAULT '',
  reason TEXT NOT NULL DEFAULT '',
  changed_paths TEXT NOT NULL DEFAULT '[]',
  error_count INTEGER NOT NULL DEFAULT 0,
  transport_retries INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS metric_spans_run ON metric_spans(run_id,kind);
CREATE INDEX IF NOT EXISTS metric_spans_task ON metric_spans(task_id,attempt_id);
CREATE INDEX IF NOT EXISTS metric_spans_created ON metric_spans(created_at);
CREATE INDEX IF NOT EXISTS usage_records_run ON usage_records(run_id);
`)
	return err
}

func (s *Service) AddSpan(ctx context.Context, span domain.MetricSpan) error {
	return insertSpan(ctx, s.db, span)
}

func (s *Service) AddSpanTx(ctx context.Context, tx *sql.Tx, span domain.MetricSpan) error {
	return insertSpan(ctx, tx, span)
}

func insertSpan(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, span domain.MetricSpan) error {
	if span.ID == "" {
		span.ID = domain.NewID("span")
	}
	started, ended := "", ""
	if !span.StartedAt.IsZero() {
		started = span.StartedAt.Format(time.RFC3339Nano)
	}
	if !span.EndedAt.IsZero() {
		ended = span.EndedAt.Format(time.RFC3339Nano)
	}
	paths, _ := json.Marshal(span.ChangedPaths)
	if len(paths) == 0 {
		paths = []byte("[]")
	}
	_, err := db.ExecContext(ctx, `INSERT INTO metric_spans(id,kind,name,session_id,run_id,pool,task_id,attempt_id,agent_id,parent_id,step,request_id,provider,model,worker,effort,profile,profile_version,started_at,ended_at,duration_ms,size_before,size_after,result_type,outcome,reason,changed_paths,error_count,transport_retries,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		span.ID, span.Kind, span.Name, span.SessionID, span.RunID, span.Pool, span.TaskID, span.AttemptID, span.AgentID, span.ParentID,
		span.Step, span.RequestID, span.Provider, span.Model, span.Worker, span.Effort, span.Profile, span.ProfileVersion, started, ended,
		span.DurationMS, span.SizeBefore, span.SizeAfter, span.ResultType, span.Outcome, span.Reason, string(paths), span.ErrorCount, span.TransportRetries,
		time.Now().Format(time.RFC3339Nano))
	return err
}

func (s *Service) tableExists(ctx context.Context, name string) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name=?`, name).Scan(&n)
	return n > 0
}

func scanUsageRecord(scanner interface{ Scan(...any) error }) (Record, error) {
	var r Record
	var created, started string
	err := scanner.Scan(&r.ID, &r.RunID, &r.Pool, &r.SessionID, &r.TaskID, &r.AttemptID, &r.AgentID, &r.Provider, &r.Model, &r.Source,
		&r.Step, &r.RequestID, &r.Effort, &r.Profile, &r.ProfileVersion, &started,
		&r.DurationMS, &r.SlotWaitMS, &r.FirstTokenMS, &r.Outcome, &r.RetryReason, &r.ParentStep, &r.TransportRetries,
		&r.InputTokens, &r.OutputTokens, &r.CachedTokens, &r.ReasoningTokens, &r.Requests, &r.LastContext, &r.ContextWindow, &created)
	if err != nil {
		return r, err
	}
	r.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if started != "" {
		r.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
	}
	return r, nil
}

const recordColumns = `id,run_id,pool,session_id,task_id,attempt_id,agent_id,provider,model,source,step,request_id,effort,profile,profile_version,started_at,duration_ms,slot_wait_ms,first_token_ms,outcome,retry_reason,parent_step,transport_retries,input_tokens,output_tokens,cached_tokens,reasoning_tokens,requests,last_context,context_window,created_at`

func (s *Service) loadRecords(ctx context.Context, where string, args ...any) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+recordColumns+` FROM usage_records `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		r, err := scanUsageRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Service) loadSpans(ctx context.Context, where string, args ...any) ([]domain.MetricSpan, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id,kind,name,session_id,run_id,pool,task_id,attempt_id,agent_id,parent_id,step,request_id,provider,model,worker,effort,profile,profile_version,started_at,ended_at,duration_ms,size_before,size_after,result_type,outcome,reason,changed_paths,error_count,transport_retries,created_at
		FROM metric_spans `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.MetricSpan
	for rows.Next() {
		var sp domain.MetricSpan
		var started, ended, paths, created string
		if err := rows.Scan(&sp.ID, &sp.Kind, &sp.Name, &sp.SessionID, &sp.RunID, &sp.Pool, &sp.TaskID, &sp.AttemptID, &sp.AgentID, &sp.ParentID,
			&sp.Step, &sp.RequestID, &sp.Provider, &sp.Model, &sp.Worker, &sp.Effort, &sp.Profile, &sp.ProfileVersion, &started, &ended,
			&sp.DurationMS, &sp.SizeBefore, &sp.SizeAfter, &sp.ResultType, &sp.Outcome, &sp.Reason, &paths, &sp.ErrorCount, &sp.TransportRetries, &created); err != nil {
			return nil, err
		}
		if started != "" {
			sp.StartedAt, _ = time.Parse(time.RFC3339Nano, started)
		}
		if ended != "" {
			sp.EndedAt, _ = time.Parse(time.RFC3339Nano, ended)
		}
		_ = json.Unmarshal([]byte(paths), &sp.ChangedPaths)
		out = append(out, sp)
	}
	return out, rows.Err()
}

// LastAttempt returns the most recent task-linked model request, used by the
// Agents empty state to link to history instead of leaving a dead end.
func (s *Service) LastAttempt(ctx context.Context) (*Record, error) {
	r, err := scanUsageRecord(s.db.QueryRowContext(ctx, `SELECT `+recordColumns+` FROM usage_records WHERE task_id<>'' ORDER BY julianday(created_at) DESC, rowid DESC LIMIT 1`))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

type taskInfo struct {
	Title, Status, VerifyStatus string
}

func (s *Service) ByRun(ctx context.Context) ([]RunAgg, error) {
	records, err := s.loadRecords(ctx, `WHERE run_id<>''`)
	if err != nil {
		return nil, err
	}
	spans, err := s.loadSpans(ctx, `WHERE run_id<>''`)
	if err != nil {
		return nil, err
	}
	type runMeta struct {
		sessionID, phase string
		created, updated time.Time
	}
	runs := map[string]*runMeta{}
	ensure := func(id string) *runMeta {
		if runs[id] == nil {
			runs[id] = &runMeta{}
		}
		return runs[id]
	}
	for _, r := range records {
		ensure(r.RunID)
	}
	for _, sp := range spans {
		ensure(sp.RunID)
	}
	if s.tableExists(ctx, "runs") {
		rows, err := s.db.QueryContext(ctx, `SELECT id,session_id,phase,created_at,updated_at FROM runs`)
		if err == nil {
			for rows.Next() {
				var id, sid, phase, created, updated string
				if rows.Scan(&id, &sid, &phase, &created, &updated) == nil && id != "" {
					m := ensure(id)
					m.sessionID, m.phase = sid, phase
					m.created, _ = time.Parse(time.RFC3339Nano, created)
					m.updated, _ = time.Parse(time.RFC3339Nano, updated)
				}
			}
			rows.Close()
		}
	}
	if s.tableExists(ctx, "tracker_tasks") {
		rows, err := s.db.QueryContext(ctx, `SELECT DISTINCT run_id FROM tracker_tasks WHERE run_id<>''`)
		if err == nil {
			for rows.Next() {
				var id string
				if rows.Scan(&id) == nil && id != "" {
					ensure(id)
				}
			}
			rows.Close()
		}
	}
	tasksInfo := map[string]taskInfo{}
	if s.tableExists(ctx, "tracker_tasks") {
		rows, err := s.db.QueryContext(ctx, `SELECT id,title,status,verify_status FROM tracker_tasks`)
		if err == nil {
			for rows.Next() {
				var id string
				var ti taskInfo
				if rows.Scan(&id, &ti.Title, &ti.Status, &ti.VerifyStatus) == nil {
					tasksInfo[id] = ti
				}
			}
			rows.Close()
		}
	}
	dbAttempts := map[string]dbAttemptRow{}
	if s.tableExists(ctx, "task_attempts") {
		rows, err := s.db.QueryContext(ctx, `SELECT id,task_id,attempt_no,agent_id,worker,model,status,started_at,finished_at FROM task_attempts`)
		if err == nil {
			for rows.Next() {
				var id string
				var a dbAttemptRow
				var started string
				var finished sql.NullString
				if rows.Scan(&id, &a.TaskID, &a.AttemptNo, &a.AgentID, &a.Worker, &a.Model, &a.Status, &started, &finished) == nil {
					a.Started, _ = time.Parse(time.RFC3339Nano, started)
					if finished.Valid {
						a.Finished, _ = time.Parse(time.RFC3339Nano, finished.String)
					}
					dbAttempts[id] = a
				}
			}
			rows.Close()
		}
	}

	byRunRecords := map[string][]Record{}
	for _, r := range records {
		byRunRecords[r.RunID] = append(byRunRecords[r.RunID], r)
	}
	byRunSpans := map[string][]domain.MetricSpan{}
	for _, sp := range spans {
		byRunSpans[sp.RunID] = append(byRunSpans[sp.RunID], sp)
	}
	out := make([]RunAgg, 0, len(runs))
	for runID, meta := range runs {
		agg := buildRunAgg(runID, meta.sessionID, meta.phase, meta.created, meta.updated, byRunRecords[runID], byRunSpans[runID], tasksInfo, dbAttempts)
		out = append(out, agg)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.After(out[j].StartedAt)
		}
		return out[i].RunID > out[j].RunID
	})
	return out, nil
}

type interval struct{ start, end time.Time }

type taskBuild struct {
	agg      TaskAgg
	attempts map[string]*AttemptAgg
	models   map[string]bool
	order    []string
}

type dbAttemptRow struct {
	TaskID, AgentID, Worker, Model, Status string
	AttemptNo                              int
	Started, Finished                      time.Time
}

func buildRunAgg(runID, sessionID, phase string, runCreated, runUpdated time.Time, records []Record, spans []domain.MetricSpan, tasksInfo map[string]taskInfo, dbAttempts map[string]dbAttemptRow) RunAgg {
	agg := RunAgg{RunID: runID, SessionID: sessionID, Phase: phase, Models: []ModelAgg{}, Tasks: []TaskAgg{}}
	minTime, maxTime := time.Time{}, time.Time{}
	consider := func(t time.Time) {
		if t.IsZero() {
			return
		}
		if minTime.IsZero() || t.Before(minTime) {
			minTime = t
		}
		if maxTime.IsZero() || t.After(maxTime) {
			maxTime = t
		}
	}
	consider(runCreated)
	consider(runUpdated)
	tasks := map[string]*taskBuild{}
	taskOrder := []string{}
	ensureTask := func(id string) *taskBuild {
		if id == "" {
			id = "coordinator"
		}
		tb := tasks[id]
		if tb == nil {
			info := tasksInfo[id]
			title := info.Title
			if id == "coordinator" {
				title = "Coordinator & review"
			}
			tb = &taskBuild{agg: TaskAgg{TaskID: id, Title: title, Status: info.Status, VerifyStatus: info.VerifyStatus, Attempts: []AttemptAgg{}}, attempts: map[string]*AttemptAgg{}, models: map[string]bool{}}
			tasks[id] = tb
			taskOrder = append(taskOrder, id)
		}
		return tb
	}
	ensureAttempt := func(tb *taskBuild, attemptID, agentID string) *AttemptAgg {
		key := attemptID
		if key == "" {
			key = agentID
		}
		if key == "" {
			key = "request"
		}
		for i := range tb.agg.Attempts {
			if tb.agg.Attempts[i].AttemptID == key {
				return &tb.agg.Attempts[i]
			}
		}
		tb.agg.Attempts = append(tb.agg.Attempts, AttemptAgg{AttemptID: key})
		return &tb.agg.Attempts[len(tb.agg.Attempts)-1]
	}
	models := map[string]*ModelAgg{}
	for _, rec := range records {
		consider(rec.StartedAt)
		consider(rec.CreatedAt)
		agg.Requests += rec.Requests
		agg.TransportRetries += rec.TransportRetries
		agg.InputTokens += rec.InputTokens
		agg.OutputTokens += rec.OutputTokens
		agg.CachedTokens += rec.CachedTokens
		agg.ReasoningTokens += rec.ReasoningTokens
		if rec.RetryReason != "" {
			agg.Retries++
		}
		mkey := rec.Provider + "/" + rec.Model
		ma := models[mkey]
		if ma == nil {
			ma = &ModelAgg{Provider: rec.Provider, Model: rec.Model}
			models[mkey] = ma
		}
		ma.InputTokens += rec.InputTokens
		ma.OutputTokens += rec.OutputTokens
		ma.CachedTokens += rec.CachedTokens
		ma.Reasoning += rec.ReasoningTokens
		ma.Requests += rec.Requests
		tb := ensureTask(rec.TaskID)
		at := ensureAttempt(tb, rec.AttemptID, rec.AgentID)
		at.Requests += rec.Requests
		at.TransportRetries += rec.TransportRetries
		at.InputTokens += rec.InputTokens
		at.OutputTokens += rec.OutputTokens
		at.CachedTokens += rec.CachedTokens
		at.ReasoningTokens += rec.ReasoningTokens
		if rec.Effort != "" && at.Effort == "" {
			at.Effort = rec.Effort
		}
		if rec.ProfileVersion != "" {
			at.ProfileVersion = rec.ProfileVersion
		}
		if rec.AgentID != "" && at.AgentID == "" {
			at.AgentID = rec.AgentID
		}
		if rec.RetryReason != "" && at.RetryReason == "" {
			at.RetryReason = rec.RetryReason
		}
		if at.Outcome == "" && rec.Outcome != "" {
			at.Outcome = rec.Outcome
		}
		name := rec.Provider + "/" + rec.Model
		if rec.Model != "" && !tb.models[name] {
			tb.models[name] = true
			at.Models = append(at.Models, name)
			if at.Model == "" {
				at.Model = name
			}
		}
	}
	active := []interval{}
	known := []interval{}
	var waitMS, pausedMS int64
	addKnown := func(sp domain.MetricSpan) {
		start, end := sp.StartedAt, sp.EndedAt
		if end.IsZero() && !start.IsZero() && sp.DurationMS > 0 {
			end = start.Add(time.Duration(sp.DurationMS) * time.Millisecond)
		}
		if start.IsZero() || end.IsZero() || !end.After(start) {
			return
		}
		known = append(known, interval{start, end})
		consider(start)
		consider(end)
	}
	for _, sp := range spans {
		switch sp.Kind {
		case "attempt":
			tb := ensureTask(sp.TaskID)
			at := ensureAttempt(tb, sp.AttemptID, sp.AgentID)
			if sp.StartedAt.After(at.StartedAt) || at.StartedAt.IsZero() {
				at.StartedAt = sp.StartedAt
			}
			if sp.EndedAt.After(at.FinishedAt) {
				at.FinishedAt = sp.EndedAt
			}
			if sp.DurationMS > 0 {
				at.DurationMS = sp.DurationMS
			} else if !sp.StartedAt.IsZero() && !sp.EndedAt.IsZero() {
				at.DurationMS = sp.EndedAt.Sub(sp.StartedAt).Milliseconds()
			}
			if sp.Outcome != "" {
				at.Outcome, at.Status = sp.Outcome, sp.Outcome
			}
			if sp.Reason != "" {
				at.RetryReason = sp.Reason
				agg.Retries++
			}
			if sp.AgentID != "" {
				at.AgentID = sp.AgentID
			}
			if sp.Worker != "" {
				at.Worker = sp.Worker
			}
			if sp.Model != "" {
				at.Model = sp.Model
			}
			if sp.Effort != "" {
				at.Effort = sp.Effort
			}
			if sp.ProfileVersion != "" {
				at.ProfileVersion = sp.ProfileVersion
			}
			if !sp.StartedAt.IsZero() && !sp.EndedAt.IsZero() {
				active = append(active, interval{sp.StartedAt, sp.EndedAt})
				addKnown(sp)
			}
		case "interval":
			addKnown(sp)
			if strings.HasPrefix(sp.Name, "waiting_") {
				waitMS += sp.DurationMS
				if sp.DurationMS == 0 && !sp.StartedAt.IsZero() && !sp.EndedAt.IsZero() {
					waitMS += sp.EndedAt.Sub(sp.StartedAt).Milliseconds()
				}
				if sp.TaskID != "" {
					tb := ensureTask(sp.TaskID)
					at := ensureAttempt(tb, sp.AttemptID, "")
					at.WaitMS += sp.DurationMS
				}
			}
			if sp.Name == "paused" {
				pausedMS += sp.DurationMS
				if sp.DurationMS == 0 && !sp.StartedAt.IsZero() && !sp.EndedAt.IsZero() {
					pausedMS += sp.EndedAt.Sub(sp.StartedAt).Milliseconds()
				}
			}
		}
	}
	// Fallback to tracker attempt rows when a legacy attempt has no span.
	for id, a := range dbAttempts {
		tb := ensureTask(a.TaskID)
		var found *AttemptAgg
		for i := range tb.agg.Attempts {
			if tb.agg.Attempts[i].AttemptID == id {
				found = &tb.agg.Attempts[i]
				break
			}
		}
		if found == nil {
			at := ensureAttempt(tb, id, a.AgentID)
			at.AttemptNo, at.AgentID, at.Worker, at.Model, at.Status = a.AttemptNo, a.AgentID, a.Worker, a.Model, a.Status
			at.StartedAt, at.FinishedAt = a.Started, a.Finished
			if !a.Started.IsZero() && !a.Finished.IsZero() {
				at.DurationMS = a.Finished.Sub(a.Started).Milliseconds()
			}
		}
	}
	for _, tb := range tasks {
		sort.SliceStable(tb.agg.Attempts, func(i, j int) bool {
			if tb.agg.Attempts[i].AttemptNo != tb.agg.Attempts[j].AttemptNo {
				return tb.agg.Attempts[i].AttemptNo < tb.agg.Attempts[j].AttemptNo
			}
			return tb.agg.Attempts[i].StartedAt.Before(tb.agg.Attempts[j].StartedAt)
		})
	}
	sort.SliceStable(taskOrder, func(i, j int) bool { return taskOrder[i] < taskOrder[j] })
	for _, id := range taskOrder {
		tb := tasks[id]
		agg.Tasks = append(agg.Tasks, tb.agg)
	}
	modelList := make([]ModelAgg, 0, len(models))
	for _, m := range models {
		modelList = append(modelList, *m)
	}
	sort.SliceStable(modelList, func(i, j int) bool {
		return modelList[i].Requests > modelList[j].Requests
	})
	agg.Models = modelList
	for _, tb := range tasks {
		for _, at := range tb.agg.Attempts {
			agg.WorkerMS += at.DurationMS
		}
	}
	agg.UnionActiveMS = unionDuration(active)
	agg.WaitMS = waitMS
	agg.PausedMS = pausedMS
	if !minTime.IsZero() && !maxTime.IsZero() && maxTime.After(minTime) {
		agg.StartedAt, agg.EndedAt = minTime, maxTime
		agg.CalendarMS = maxTime.Sub(minTime).Milliseconds()
		covered := unionDuration(known)
		agg.UnclassifiedMS = maxInt64(0, agg.CalendarMS-covered)
		if agg.CalendarMS > 0 {
			agg.UnclassifiedPercent = float64(int(float64(agg.UnclassifiedMS)/float64(agg.CalendarMS)*1000+0.5)) / 10
		}
	}
	return agg
}

func unionDuration(intervals []interval) int64 {
	if len(intervals) == 0 {
		return 0
	}
	list := append([]interval(nil), intervals...)
	sort.Slice(list, func(i, j int) bool { return list[i].start.Before(list[j].start) })
	var total int64
	start, end := list[0].start, list[0].end
	for _, cur := range list[1:] {
		if cur.start.After(end) {
			total += end.Sub(start).Milliseconds()
			start, end = cur.start, cur.end
			continue
		}
		if cur.end.After(end) {
			end = cur.end
		}
	}
	total += end.Sub(start).Milliseconds()
	return total
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}

func (s *Service) AnonymizedExport(ctx context.Context) (Export, error) {
	runs, err := s.ByRun(ctx)
	if err != nil {
		return Export{}, err
	}
	models, err := s.ByModel(ctx)
	if err != nil {
		return Export{}, err
	}
	export := Export{GeneratedAt: time.Now().UTC(), Models: models, Runs: []ExportRun{}, Tools: []ExportToolAgg{}}
	for _, r := range runs {
		er := ExportRun{
			RunID: hashID(r.RunID), Phase: r.Phase, CalendarMS: r.CalendarMS, WorkerMS: r.WorkerMS,
			UnionActiveMS: r.UnionActiveMS, PausedMS: r.PausedMS, WaitMS: r.WaitMS,
			UnclassifiedMS: r.UnclassifiedMS, UnclassifiedPercent: r.UnclassifiedPercent,
			Requests: r.Requests, Retries: r.Retries, TransportRetries: r.TransportRetries, InputTokens: r.InputTokens, OutputTokens: r.OutputTokens,
			CachedTokens: r.CachedTokens, ReasoningTokens: r.ReasoningTokens, Tasks: []ExportTask{}, Models: []ExportModel{},
		}
		for _, m := range r.Models {
			er.Models = append(er.Models, ExportModel{
				Provider: m.Provider, Model: m.Model, Requests: m.Requests, TransportRetries: m.TransportRetries,
				InputTokens: m.InputTokens, OutputTokens: m.OutputTokens, CachedTokens: m.CachedTokens, ReasoningTokens: m.Reasoning,
			})
		}
		for _, t := range r.Tasks {
			et := ExportTask{TaskID: hashID(t.TaskID), Status: t.Status, Attempts: []ExportAttempt{}}
			for _, a := range t.Attempts {
				et.Attempts = append(et.Attempts, ExportAttempt{
					AttemptID: hashID(a.AttemptID), AttemptNo: a.AttemptNo, Model: a.Model, Effort: a.Effort,
					Outcome: a.Outcome, RetryReason: a.RetryReason, DurationMS: a.DurationMS, WaitMS: a.WaitMS,
					Requests: a.Requests, TransportRetries: a.TransportRetries, InputTokens: a.InputTokens, OutputTokens: a.OutputTokens,
					CachedTokens: a.CachedTokens, ReasoningTokens: a.ReasoningTokens, Models: append([]string(nil), a.Models...),
				})
			}
			er.Tasks = append(er.Tasks, et)
		}
		export.Totals.Requests += er.Requests
		export.Totals.InputTokens += er.InputTokens
		export.Totals.OutputTokens += er.OutputTokens
		export.Totals.CachedTokens += er.CachedTokens
		export.Totals.ReasoningTokens += er.ReasoningTokens
		export.Totals.CalendarMS += er.CalendarMS
		export.Totals.WorkerMS += er.WorkerMS
		export.Totals.UnionActiveMS += er.UnionActiveMS
		export.Totals.UnclassifiedMS += er.UnclassifiedMS
		export.Runs = append(export.Runs, er)
	}
	if export.Totals.CalendarMS > 0 {
		export.Totals.UnclassifiedPercent = float64(int(float64(export.Totals.UnclassifiedMS)/float64(export.Totals.CalendarMS)*1000+0.5)) / 10
	}
	// Tool metrics are aggregated without arguments or file contents.
	spans, err := s.loadSpans(ctx, `WHERE kind='tool'`)
	if err == nil {
		tools := map[string]*ExportToolAgg{}
		for _, sp := range spans {
			t := tools[sp.Name]
			if t == nil {
				t = &ExportToolAgg{Name: sp.Name}
				tools[sp.Name] = t
			}
			t.Calls++
			t.Errors += sp.ErrorCount
			t.DurationMS += sp.DurationMS
			t.InputBytes += sp.SizeBefore
			t.OutputBytes += sp.SizeAfter
		}
		for _, t := range tools {
			export.Tools = append(export.Tools, *t)
		}
		sort.Slice(export.Tools, func(i, j int) bool { return export.Tools[i].Name < export.Tools[j].Name })
	}
	return export, nil
}

func (s *Service) ExportJSON(ctx context.Context) ([]byte, error) {
	data, err := s.AnonymizedExport(ctx)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(data, "", "  ")
}

// TransportRetryTotals returns per-model transport retries for exports/tests.
func (s *Service) TransportRetryTotals(ctx context.Context) (map[string]int, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider,model,SUM(transport_retries) FROM usage_records GROUP BY provider,model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var provider, model string
		var n int
		if err := rows.Scan(&provider, &model, &n); err != nil {
			return nil, err
		}
		out[provider+"/"+model] = n
	}
	return out, rows.Err()
}

func hashID(id string) string {
	if id == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(id))
	return "id_" + hex.EncodeToString(sum[:4])
}
