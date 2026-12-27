package questions

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/tracker"
)

type Option struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Recommended bool   `json:"recommended,omitempty"`
}

type Question struct {
	ID          string   `json:"id"`
	Text        string   `json:"text"`
	Type        string   `json:"type"` // single | multiple | text
	AllowCustom bool     `json:"allow_custom"`
	Required    bool     `json:"required"`
	Options     []Option `json:"options,omitempty"`
	Selected    []string `json:"selected,omitempty"`
	CustomText  string   `json:"custom_text,omitempty"`
}

type AnswerSet struct {
	SetID      string              `json:"set_id"`
	Answers    map[string]Question `json:"answers"`
	AnsweredBy string              `json:"answered_by"`
	Cancelled  bool                `json:"cancelled"`
}

type Set struct {
	ID           string     `json:"id"`
	SessionID    string     `json:"session_id,omitempty"`
	TaskID       string     `json:"task_id,omitempty"`
	AttemptID    string     `json:"attempt_id,omitempty"`
	AgentID      string     `json:"agent_id,omitempty"`
	Title        string     `json:"title"`
	Category     string     `json:"category"`
	Status       string     `json:"status"`
	TaskContext  string     `json:"task_context,omitempty"`
	AgentContext string     `json:"agent_context,omitempty"`
	Questions    []Question `json:"questions"`
	CreatedAt    time.Time  `json:"created_at"`
	AnsweredAt   *time.Time `json:"answered_at,omitempty"`
	AnsweredBy   string     `json:"answered_by,omitempty"`
}

type Service struct {
	db      *sql.DB
	tracker *tracker.Service
	bus     *event.Bus
	mu      sync.Mutex
	waiters map[string]chan AnswerSet
}

func New(db *sql.DB, tr *tracker.Service, bus *event.Bus) (*Service, error) {
	s := &Service{db: db, tracker: tr, bus: bus, waiters: map[string]chan AnswerSet{}}
	if err := s.migrate(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Service) migrate() error {
	_, err := s.db.Exec(`
CREATE TABLE IF NOT EXISTS question_sets (
 id TEXT PRIMARY KEY, session_id TEXT NOT NULL DEFAULT '', task_id TEXT NOT NULL DEFAULT '', attempt_id TEXT NOT NULL DEFAULT '', agent_id TEXT NOT NULL DEFAULT '',
 title TEXT NOT NULL, category TEXT NOT NULL DEFAULT 'clarification', status TEXT NOT NULL,
 task_context TEXT NOT NULL DEFAULT '', agent_context TEXT NOT NULL DEFAULT '', data TEXT NOT NULL, created_at TEXT NOT NULL, answered_at TEXT,
 answered_by TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS question_sets_status ON question_sets(status,created_at);
CREATE TABLE IF NOT EXISTS task_blockers (
 task_id TEXT NOT NULL, kind TEXT NOT NULL, ref_id TEXT NOT NULL, reason TEXT NOT NULL DEFAULT '', created_at TEXT NOT NULL, resolved_at TEXT,
 PRIMARY KEY(task_id,kind,ref_id)
);
`)
	if err != nil {
		return err
	}
	// Older databases do not have this column yet.
	_, _ = s.db.Exec(`ALTER TABLE question_sets ADD COLUMN answered_by TEXT NOT NULL DEFAULT ''`)
	return nil
}

func validateQuestions(questions []Question) error {
	if len(questions) == 0 {
		return fmt.Errorf("question set is empty")
	}
	seenIDs := map[string]bool{}
	for i := range questions {
		q := &questions[i]
		q.Text = strings.TrimSpace(q.Text)
		if q.Text == "" {
			return fmt.Errorf("question %d has no text", i+1)
		}
		if q.ID == "" {
			q.ID = fmt.Sprintf("q%d", i+1)
		}
		if seenIDs[q.ID] {
			return fmt.Errorf("duplicate question id %q", q.ID)
		}
		seenIDs[q.ID] = true
		if q.Type == "" {
			q.Type = "text"
		}
		switch q.Type {
		case "text":
			if len(q.Options) > 0 {
				return fmt.Errorf("text question %q cannot have options", q.ID)
			}
		case "single", "multiple":
			if len(q.Options) == 0 {
				return fmt.Errorf("%s question %q needs at least one option", q.Type, q.ID)
			}
		default:
			return fmt.Errorf("question %q has unknown type %q", q.ID, q.Type)
		}
		seenOptions := map[string]bool{}
		for j := range q.Options {
			opt := &q.Options[j]
			if opt.ID == "" {
				opt.ID = fmt.Sprintf("o%d", j+1)
			}
			if seenOptions[opt.ID] {
				return fmt.Errorf("question %q has duplicate option id %q", q.ID, opt.ID)
			}
			seenOptions[opt.ID] = true
			opt.Label = strings.TrimSpace(opt.Label)
			if opt.Label == "" {
				return fmt.Errorf("question %q option %q has no label", q.ID, opt.ID)
			}
		}
	}
	return nil
}

func validateAnswers(set *Set, answers map[string]Question) error {
	known := make(map[string]bool, len(set.Questions))
	for _, q := range set.Questions {
		known[q.ID] = true
	}
	for id := range answers {
		if !known[id] {
			return fmt.Errorf("unknown question %q", id)
		}
	}
	for i := range set.Questions {
		q := &set.Questions[i]
		a := answers[q.ID]
		q.Selected = nil
		q.CustomText = strings.TrimSpace(a.CustomText)
		if q.Type == "text" {
			if q.CustomText == "" && len(a.Selected) > 0 {
				// Accept older clients that sent free text in selected.
				q.CustomText = strings.TrimSpace(a.Selected[0])
			}
			if q.Required && q.CustomText == "" {
				return fmt.Errorf("question %q is required", q.ID)
			}
			continue
		}
		optionIDs := map[string]bool{}
		for _, opt := range q.Options {
			optionIDs[opt.ID] = true
		}
		seen := map[string]bool{}
		for _, id := range a.Selected {
			if !optionIDs[id] {
				return fmt.Errorf("question %q has unknown option %q", q.ID, id)
			}
			if seen[id] {
				continue
			}
			seen[id] = true
			q.Selected = append(q.Selected, id)
		}
		switch q.Type {
		case "single":
			if len(q.Selected) > 1 {
				return fmt.Errorf("question %q allows only one option", q.ID)
			}
		case "multiple":
		default:
			return fmt.Errorf("question %q has unknown type %q", q.ID, q.Type)
		}
		if q.CustomText != "" && !q.AllowCustom {
			return fmt.Errorf("question %q does not allow a custom answer", q.ID)
		}
		if q.Required && len(q.Selected) == 0 && q.CustomText == "" {
			return fmt.Errorf("question %q is required", q.ID)
		}
	}
	return nil
}

func (s *Service) Create(ctx context.Context, set Set, autonomous bool) (*Set, error) {
	if err := validateQuestions(set.Questions); err != nil {
		return nil, err
	}
	if set.ID == "" {
		set.ID = domain.NewID("q")
	}
	if set.Status == "" {
		if autonomous {
			set.Status = "pending_human"
		} else {
			set.Status = "pending_answer"
		}
	}
	if set.Title == "" {
		set.Title = set.Questions[0].Text
	}
	if set.Category == "" {
		set.Category = "clarification"
	}
	set.CreatedAt = time.Now()
	data, _ := json.Marshal(set.Questions)
	_, err := s.db.ExecContext(ctx, `INSERT INTO question_sets(id,session_id,task_id,attempt_id,agent_id,title,category,status,task_context,agent_context,data,created_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`,
		set.ID, set.SessionID, set.TaskID, set.AttemptID, set.AgentID, set.Title, set.Category, set.Status, set.TaskContext, set.AgentContext, data, set.CreatedAt.Format(time.RFC3339Nano))
	if err != nil {
		return nil, err
	}
	if autonomous && set.TaskID != "" && s.tracker != nil {
		_, _ = s.db.ExecContext(ctx, `INSERT INTO task_blockers(task_id,kind,ref_id,reason,created_at) VALUES(?,?,?,?,?) ON CONFLICT(task_id,kind,ref_id) DO NOTHING`,
			set.TaskID, "question", set.ID, set.Title, set.CreatedAt.Format(time.RFC3339Nano))
		_ = s.tracker.SetTaskStatus(ctx, set.TaskID, tracker.StatusBlocked, "question")
	}
	s.publish(set, "question.created")
	return &set, nil
}

func (s *Service) Delete(ctx context.Context, setID string) error {
	set, err := s.Get(ctx, setID)
	if err != nil {
		return err
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM question_sets WHERE id=?`, setID); err != nil {
		return err
	}
	if set.TaskID != "" {
		_, _ = s.db.ExecContext(ctx, `DELETE FROM task_blockers WHERE task_id=? AND kind='question' AND ref_id=?`, set.TaskID, setID)
		if s.tracker != nil && s.unblocked(ctx, set.TaskID) {
			_ = s.tracker.SetTaskStatus(ctx, set.TaskID, tracker.StatusReady, "question")
		}
	}
	s.deliver(AnswerSet{SetID: setID, Cancelled: true})
	if s.bus != nil {
		s.bus.Publish(domain.Event{Time: time.Now(), SessionID: set.SessionID, TaskID: set.TaskID, Type: "question.deleted", Text: set.Title, Payload: set})
	}
	return nil
}

func (set *Set) answerSet() AnswerSet {
	answers := make(map[string]Question, len(set.Questions))
	for _, q := range set.Questions {
		answers[q.ID] = q
	}
	return AnswerSet{SetID: set.ID, Answers: answers, AnsweredBy: set.AnsweredBy}
}

func (s *Service) deliver(answer AnswerSet) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if ch := s.waiters[answer.SetID]; ch != nil {
		// An answer and a deletion may overlap. Only the first wakes the tool.
		select {
		case ch <- answer:
		default:
		}
	}
}

func (s *Service) Wait(ctx context.Context, set *Set) (AnswerSet, error) {
	ch := make(chan AnswerSet, 1)
	s.mu.Lock()
	s.waiters[set.ID] = ch
	s.mu.Unlock()
	defer func() { s.mu.Lock(); delete(s.waiters, set.ID); s.mu.Unlock() }()
	// Create publishes question.created before the tool can register. Subscribe
	// first, then recover any answer or deletion that already reached SQLite.
	saved, err := s.Get(ctx, set.ID)
	if err == sql.ErrNoRows {
		return AnswerSet{SetID: set.ID, Cancelled: true}, nil
	}
	if err != nil {
		return AnswerSet{}, err
	}
	if saved.Status == "answered" {
		return saved.answerSet(), nil
	}
	select {
	case <-ctx.Done():
		return AnswerSet{}, ctx.Err()
	case a := <-ch:
		return a, nil
	}
}

func (s *Service) Answer(ctx context.Context, setID string, answers map[string]Question, by string) (*Set, error) {
	set, err := s.Get(ctx, setID)
	if err != nil {
		return nil, err
	}
	if set.Status == "answered" {
		return nil, fmt.Errorf("question set is already answered")
	}
	if err := validateAnswers(set, answers); err != nil {
		return nil, err
	}
	now := time.Now()
	set.Status = "answered"
	set.AnsweredAt = &now
	set.AnsweredBy = by
	data, _ := json.Marshal(set.Questions)
	result, err := s.db.ExecContext(ctx, `UPDATE question_sets SET status=?,data=?,answered_at=?,answered_by=? WHERE id=? AND status <> 'answered'`, set.Status, data, now.Format(time.RFC3339Nano), by, set.ID)
	if err != nil {
		return nil, err
	}
	if n, err := result.RowsAffected(); err != nil {
		return nil, err
	} else if n == 0 {
		return nil, fmt.Errorf("question set is already answered or deleted")
	}
	if set.TaskID != "" && s.tracker != nil {
		_, _ = s.db.ExecContext(ctx, `UPDATE task_blockers SET resolved_at=? WHERE task_id=? AND kind='question' AND ref_id=?`, now.Format(time.RFC3339Nano), set.TaskID, set.ID)
		if s.unblocked(ctx, set.TaskID) {
			_ = s.tracker.SetTaskStatus(ctx, set.TaskID, tracker.StatusReady, "question")
		}
	}
	s.publish(*set, "question.answered")
	s.deliver(set.answerSet())
	return set, nil
}

func (s *Service) unblocked(ctx context.Context, taskID string) bool {
	var n int
	_ = s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task_blockers WHERE task_id=? AND resolved_at IS NULL`, taskID).Scan(&n)
	return n == 0
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanSet(row rowScanner) (*Set, error) {
	var set Set
	var data, created string
	var answered sql.NullString
	if err := row.Scan(&set.ID, &set.SessionID, &set.TaskID, &set.AttemptID, &set.AgentID, &set.Title, &set.Category, &set.Status, &set.TaskContext, &set.AgentContext, &data, &created, &answered, &set.AnsweredBy); err != nil {
		return nil, err
	}
	if err := json.Unmarshal([]byte(data), &set.Questions); err != nil {
		return nil, err
	}
	set.CreatedAt, _ = time.Parse(time.RFC3339Nano, created)
	if answered.Valid {
		t, _ := time.Parse(time.RFC3339Nano, answered.String)
		set.AnsweredAt = &t
	}
	return &set, nil
}

func (s *Service) Get(ctx context.Context, id string) (*Set, error) {
	return scanSet(s.db.QueryRowContext(ctx, `SELECT id,session_id,task_id,attempt_id,agent_id,title,category,status,task_context,agent_context,data,created_at,answered_at,answered_by FROM question_sets WHERE id=?`, id))
}

// List returns every question set, including in-chat clarifications.
func (s *Service) List(ctx context.Context, status string) ([]Set, error) {
	return s.list(ctx, status, false)
}

// ListAutonomous returns only questions that belong to background work. In-chat
// ask_user clarifications are answered inline in the conversation instead.
func (s *Service) ListAutonomous(ctx context.Context, status string) ([]Set, error) {
	return s.list(ctx, status, true)
}

func (s *Service) list(ctx context.Context, status string, autonomousOnly bool) ([]Set, error) {
	q := `SELECT id,session_id,task_id,attempt_id,agent_id,title,category,status,task_context,agent_context,data,created_at,answered_at,answered_by FROM question_sets`
	conditions := []string{}
	args := []any{}
	if autonomousOnly {
		conditions = append(conditions, `task_id != ''`)
	}
	if status != "" {
		conditions = append(conditions, `status=?`)
		args = append(args, status)
	}
	if len(conditions) > 0 {
		q += ` WHERE ` + strings.Join(conditions, ` AND `)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Set
	for rows.Next() {
		set, err := scanSet(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *set)
	}
	return out, rows.Err()
}

// PendingForSession returns the active in-chat question for a conversation, so
// the client can restore it after a reload or reconnect.
func (s *Service) PendingForSession(ctx context.Context, sessionID string) (*Set, error) {
	if sessionID == "" {
		return nil, nil
	}
	var id string
	err := s.db.QueryRowContext(ctx,
		`SELECT id FROM question_sets WHERE session_id=? AND task_id='' AND status='pending_answer' ORDER BY created_at DESC LIMIT 1`,
		sessionID).Scan(&id)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// CleanupPendingInteractive removes orphaned in-chat questions. An agent that
// was waiting for one cannot survive a process restart.
func (s *Service) CleanupPendingInteractive(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM question_sets WHERE task_id='' AND status='pending_answer'`)
	return err
}

func (s *Service) Count(ctx context.Context) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM question_sets WHERE task_id != '' AND status IN ('pending_human','pending_answer','pending_master')`).Scan(&n)
	return n, err
}

func (s *Service) publish(set Set, typ string) {
	if s.bus != nil {
		s.bus.Publish(domain.Event{Time: time.Now(), SessionID: set.SessionID, TaskID: set.TaskID, Type: typ, Text: set.Title, Payload: set})
	}
}
