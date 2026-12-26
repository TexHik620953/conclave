package usage

import (
	"context"
	"database/sql"
	"sort"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

type Record struct {
	ID              string    `json:"id"`
	SessionID       string    `json:"session_id,omitempty"`
	TaskID          string    `json:"task_id,omitempty"`
	AttemptID       string    `json:"attempt_id,omitempty"`
	AgentID         string    `json:"agent_id,omitempty"`
	Provider        string    `json:"provider"`
	Model           string    `json:"model"`
	Source          string    `json:"source"`
	InputTokens     int       `json:"input_tokens"`
	OutputTokens    int       `json:"output_tokens"`
	CachedTokens    int       `json:"cached_tokens"`
	ReasoningTokens int       `json:"reasoning_tokens"`
	Requests        int       `json:"requests"`
	LastContext     int       `json:"last_context"`
	ContextWindow   int       `json:"context_window"`
	CreatedAt       time.Time `json:"created_at"`
}

type ModelAgg struct {
	Provider      string `json:"provider"`
	Model         string `json:"model"`
	InputTokens   int    `json:"input_tokens"`
	OutputTokens  int    `json:"output_tokens"`
	CachedTokens  int    `json:"cached_tokens"`
	Reasoning     int    `json:"reasoning_tokens"`
	Requests      int    `json:"requests"`
	LastContext   int    `json:"last_context"`
	ContextWindow int    `json:"context_window"`
	Sessions      int    `json:"sessions"`
	Tasks         int    `json:"tasks"`
}

type SessionAgg struct {
	SessionID       string     `json:"session_id"`
	InputTokens     int        `json:"input_tokens"`
	OutputTokens    int        `json:"output_tokens"`
	CachedTokens    int        `json:"cached_tokens"`
	ReasoningTokens int        `json:"reasoning_tokens"`
	Requests        int        `json:"requests"`
	LastContext     int        `json:"last_context"`
	ContextWindow   int        `json:"context_window"`
	LastUsedAt      time.Time  `json:"last_used_at"`
	Models          []ModelAgg `json:"models"`
	TaskIDs         []string   `json:"task_ids"`
}

type Service struct{ db *sql.DB }

func New(db *sql.DB) (*Service, error) {
	_, err := db.Exec(`
CREATE TABLE IF NOT EXISTS usage_records (
  id TEXT PRIMARY KEY,
  session_id TEXT NOT NULL DEFAULT '',
  task_id TEXT NOT NULL DEFAULT '',
  attempt_id TEXT NOT NULL DEFAULT '',
  agent_id TEXT NOT NULL DEFAULT '',
  provider TEXT NOT NULL,
  model TEXT NOT NULL,
  source TEXT NOT NULL,
  input_tokens INTEGER NOT NULL DEFAULT 0,
  output_tokens INTEGER NOT NULL DEFAULT 0,
  cached_tokens INTEGER NOT NULL DEFAULT 0,
  reasoning_tokens INTEGER NOT NULL DEFAULT 0,
  requests INTEGER NOT NULL DEFAULT 1,
  last_context INTEGER NOT NULL DEFAULT 0,
  context_window INTEGER NOT NULL DEFAULT 0,
  created_at TEXT NOT NULL
);
CREATE INDEX IF NOT EXISTS usage_records_model ON usage_records(provider,model);
CREATE INDEX IF NOT EXISTS usage_records_session ON usage_records(session_id,provider,model);
CREATE INDEX IF NOT EXISTS usage_records_task ON usage_records(task_id);
`)
	if err != nil {
		return nil, err
	}
	return &Service{db: db}, nil
}

func (s *Service) Add(ctx context.Context, r Record) error {
	return insert(ctx, s.db, r)
}

func (s *Service) AddTx(ctx context.Context, tx *sql.Tx, r Record) error {
	return insert(ctx, tx, r)
}

func insert(ctx context.Context, db interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
}, r Record) error {
	if r.ID == "" {
		r.ID = domain.NewID("usage")
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now()
	}
	_, err := db.ExecContext(ctx, `INSERT INTO usage_records(id,session_id,task_id,attempt_id,agent_id,provider,model,source,input_tokens,output_tokens,cached_tokens,reasoning_tokens,requests,last_context,context_window,created_at)
		VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.ID, r.SessionID, r.TaskID, r.AttemptID, r.AgentID, r.Provider, r.Model, r.Source,
		r.InputTokens, r.OutputTokens, r.CachedTokens, r.ReasoningTokens, r.Requests,
		r.LastContext, r.ContextWindow, r.CreatedAt.Format(time.RFC3339Nano))
	return err
}

func (s *Service) ByModel(ctx context.Context) ([]ModelAgg, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT u.provider,u.model,
		SUM(u.input_tokens),SUM(u.output_tokens),SUM(u.cached_tokens),SUM(u.reasoning_tokens),SUM(u.requests),
		COALESCE((SELECT l.last_context FROM usage_records l WHERE l.provider=u.provider AND l.model=u.model ORDER BY julianday(l.created_at) DESC, l.rowid DESC LIMIT 1),0),
		COALESCE((SELECT l.context_window FROM usage_records l WHERE l.provider=u.provider AND l.model=u.model ORDER BY julianday(l.created_at) DESC, l.rowid DESC LIMIT 1),0),
		COUNT(DISTINCT CASE WHEN u.session_id<>'' THEN u.session_id END),
		COUNT(DISTINCT CASE WHEN u.task_id<>'' THEN u.task_id END)
		FROM usage_records u GROUP BY u.provider,u.model
		ORDER BY SUM(u.input_tokens)+SUM(u.output_tokens) DESC, u.provider, u.model`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelAgg
	for rows.Next() {
		var m ModelAgg
		if err := rows.Scan(&m.Provider, &m.Model, &m.InputTokens, &m.OutputTokens, &m.CachedTokens, &m.Reasoning, &m.Requests, &m.LastContext, &m.ContextWindow, &m.Sessions, &m.Tasks); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

func (s *Service) BySession(ctx context.Context) ([]SessionAgg, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT session_id,provider,model,
		SUM(input_tokens),SUM(output_tokens),SUM(cached_tokens),SUM(reasoning_tokens),SUM(requests),
		MAX(last_context),MAX(context_window),COUNT(DISTINCT CASE WHEN task_id<>'' THEN task_id END),MAX(created_at)
		FROM usage_records GROUP BY session_id,provider,model`)
	if err != nil {
		return nil, err
	}
	bySession := map[string]*SessionAgg{}
	for rows.Next() {
		var sid, lastUsed string
		var m ModelAgg
		if err := rows.Scan(&sid, &m.Provider, &m.Model, &m.InputTokens, &m.OutputTokens, &m.CachedTokens, &m.Reasoning, &m.Requests, &m.LastContext, &m.ContextWindow, &m.Tasks, &lastUsed); err != nil {
			rows.Close()
			return nil, err
		}
		a := bySession[sid]
		if a == nil {
			a = &SessionAgg{SessionID: sid, Models: []ModelAgg{}, TaskIDs: []string{}}
			bySession[sid] = a
		}
		a.Models = append(a.Models, m)
		a.InputTokens += m.InputTokens
		a.OutputTokens += m.OutputTokens
		a.CachedTokens += m.CachedTokens
		a.ReasoningTokens += m.Reasoning
		a.Requests += m.Requests
		if m.LastContext > a.LastContext {
			a.LastContext = m.LastContext
		}
		if m.ContextWindow > a.ContextWindow {
			a.ContextWindow = m.ContextWindow
		}
		if when, err := time.Parse(time.RFC3339Nano, lastUsed); err == nil && when.After(a.LastUsedAt) {
			a.LastUsedAt = when
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	taskRows, err := s.db.QueryContext(ctx, `SELECT DISTINCT session_id,task_id FROM usage_records WHERE task_id<>'' ORDER BY session_id,task_id`)
	if err != nil {
		return nil, err
	}
	for taskRows.Next() {
		var sid, taskID string
		if err := taskRows.Scan(&sid, &taskID); err != nil {
			taskRows.Close()
			return nil, err
		}
		if a := bySession[sid]; a != nil {
			a.TaskIDs = append(a.TaskIDs, taskID)
		}
	}
	if err := taskRows.Err(); err != nil {
		taskRows.Close()
		return nil, err
	}
	taskRows.Close()
	out := make([]SessionAgg, 0, len(bySession))
	for _, a := range bySession {
		sort.SliceStable(a.Models, func(i, j int) bool {
			return a.Models[i].InputTokens+a.Models[i].OutputTokens > a.Models[j].InputTokens+a.Models[j].OutputTokens
		})
		out = append(out, *a)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if !out[i].LastUsedAt.Equal(out[j].LastUsedAt) {
			return out[i].LastUsedAt.After(out[j].LastUsedAt)
		}
		return out[i].InputTokens+out[i].OutputTokens > out[j].InputTokens+out[j].OutputTokens
	})
	return out, nil
}

func (s *Service) ByTask(ctx context.Context, taskID string) ([]ModelAgg, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT provider,model,SUM(input_tokens),SUM(output_tokens),SUM(cached_tokens),SUM(reasoning_tokens),SUM(requests),MAX(last_context),MAX(context_window),0,1
		FROM usage_records WHERE task_id=? GROUP BY provider,model`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ModelAgg
	for rows.Next() {
		var m ModelAgg
		if err := rows.Scan(&m.Provider, &m.Model, &m.InputTokens, &m.OutputTokens, &m.CachedTokens, &m.Reasoning, &m.Requests, &m.LastContext, &m.ContextWindow, &m.Sessions, &m.Tasks); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}
