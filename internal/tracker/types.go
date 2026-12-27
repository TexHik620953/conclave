package tracker

import (
	"strings"
	"time"
)

type TaskStatus string

const (
	StatusBacklog       TaskStatus = "backlog"
	StatusReady         TaskStatus = "ready"
	StatusClaimed       TaskStatus = "claimed"
	StatusInProgress    TaskStatus = "in_progress"
	StatusNeedsPlanning TaskStatus = "needs_planning"
	StatusReview        TaskStatus = "review"
	StatusDone          TaskStatus = "done"
	StatusBlocked       TaskStatus = "blocked"
	StatusCancelled     TaskStatus = "cancelled"
)

type Task struct {
	ID                 string       `json:"id"`
	ProjectID          string       `json:"project_id"`
	Number             int          `json:"number"`
	Title              string       `json:"title"`
	Description        string       `json:"description"`
	Context            string       `json:"context"`
	Requirements       []string     `json:"requirements,omitempty"`
	Constraints        []string     `json:"constraints,omitempty"`
	Verification       []string     `json:"verification,omitempty"`
	OutOfScope         []string     `json:"out_of_scope,omitempty"`
	Complexity         int          `json:"complexity"`
	ComplexityReason   string       `json:"complexity_reason,omitempty"`
	Priority           int          `json:"priority"`
	Status             TaskStatus   `json:"status"`
	Component          string       `json:"component,omitempty"`
	Labels             []string     `json:"labels,omitempty"`
	Epic               string       `json:"epic,omitempty"`
	Kind               string       `json:"kind,omitempty"`
	ParentID           string       `json:"parent_id,omitempty"`
	DependsOn          []string     `json:"depends_on,omitempty"`
	WriteScope         []string     `json:"write_scope,omitempty"`
	Acceptance         []string     `json:"acceptance,omitempty"`
	CreatedBy          string       `json:"created_by"`
	OriginSessionID    string       `json:"origin_session_id,omitempty"`
	Assignee           string       `json:"assignee,omitempty"`
	RunID              string       `json:"run_id,omitempty"`
	BatchID            string       `json:"batch_id,omitempty"`
	WorkerID           string       `json:"worker_id,omitempty"`
	Attempts           int          `json:"attempts"`
	Revision           int64        `json:"revision"`
	Branch             string       `json:"branch,omitempty"`
	BaseCommit         string       `json:"base_commit,omitempty"`
	Commit             string       `json:"commit,omitempty"`
	VerifyStatus       string       `json:"verify_status,omitempty"`
	VerifyOutput       string       `json:"verify_output,omitempty"`
	ClaimOwner         string       `json:"claim_owner,omitempty"`
	ClaimUntil         *time.Time   `json:"claim_until,omitempty"`
	FailureReason      string       `json:"failure_reason,omitempty"`
	FailureAt          *time.Time   `json:"failure_at,omitempty"`
	Blockers           []Blocker    `json:"blockers,omitempty"`
	CreatedAt          time.Time    `json:"created_at"`
	UpdatedAt          time.Time    `json:"updated_at"`
	ReadyAt            *time.Time   `json:"ready_at,omitempty"`
	ReplacesTaskID     string       `json:"replaces_task_id,omitempty"`
	CancelReason       string       `json:"cancel_reason,omitempty"`
	AllowedTransitions []TaskStatus `json:"allowed_transitions,omitempty"`
}

type Result struct {
	ID        string     `json:"id"`
	TaskID    string     `json:"task_id"`
	AttemptID string     `json:"attempt_id"`
	AttemptNo int        `json:"attempt_no"`
	Content   string     `json:"content"`
	Verdict   string     `json:"verdict"`
	Feedback  string     `json:"feedback,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
	DecidedAt *time.Time `json:"decided_at,omitempty"`
	DecidedBy string     `json:"decided_by,omitempty"`
}

type Blocker struct {
	TaskID     string     `json:"task_id"`
	Kind       string     `json:"kind"`
	RefID      string     `json:"ref_id"`
	Reason     string     `json:"reason,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	ResolvedAt *time.Time `json:"resolved_at,omitempty"`
}

type Comment struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	Author    string    `json:"author"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

type Event struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	Type      string    `json:"type"`
	Actor     string    `json:"actor"`
	Data      string    `json:"data,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

type Project struct {
	ID        string    `json:"id"`
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	Root      string    `json:"root"`
	Remote    string    `json:"remote,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

const (
	BindingLinked            = "linked"
	BindingNeedsConfirmation = "needs_binding"
)

type ProjectCandidate struct {
	Project
	TaskCount  int       `json:"task_count"`
	Paths      []string  `json:"paths,omitempty"`
	Origins    []string  `json:"origins,omitempty"`
	LastUsedAt time.Time `json:"last_used_at,omitempty"`
}

type ProjectBinding struct {
	Status         string             `json:"status"`
	Path           string             `json:"path"`
	ObservedRoot   string             `json:"observed_root,omitempty"`
	ObservedRemote string             `json:"observed_remote,omitempty"`
	Message        string             `json:"message,omitempty"`
	Candidates     []ProjectCandidate `json:"candidates,omitempty"`
}

type Filter struct {
	Status     []TaskStatus
	Complexity []int
	Priority   []int
	Component  string
	Label      string
	Epic       string
	Assignee   string
	Search     string
	Limit      int
	Offset     int
}

type CreateInput struct {
	Title            string
	Description      string
	Context          string
	Requirements     []string
	Constraints      []string
	Verification     []string
	OutOfScope       []string
	ComplexityReason string
	Complexity       int
	Priority         int
	Status           TaskStatus
	Component        string
	Labels           []string
	Epic             string
	Kind             string
	ParentID         string
	DependsOn        []string
	WriteScope       []string
	Acceptance       []string
	CreatedBy        string
	OriginSessionID  string
	Assignee         string
	RunID            string
	BatchID          string
	WorkerID         string
	BaseCommit       string
	ReplacesTaskID   string
}

type ClaimScope string

const ProjectScope ClaimScope = "project"

// RunScope restricts the queue to tasks owned by one Team run.
func RunScope(runID string) ClaimScope { return ClaimScope("run:" + runID) }

type WorkerSlot struct {
	ID           string
	Complexities []int
	Labels       []string
}

// DetectProject observes the repository root and remote for cwd. Project IDs
// are local and persisted on creation, never derived from the remote or path:
// either can change when a repository is copied, moved or reconnected.
func DetectProject(cwd string) Project {
	obs := observeProject(cwd)
	return Project{Key: obs.key, Name: obs.name, Root: obs.root, Remote: obs.remote}
}

func normalizeRemote(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "git@") {
		s = strings.TrimPrefix(s, "git@")
		if i := strings.IndexByte(s, ':'); i >= 0 {
			s = s[:i] + "/" + s[i+1:]
		}
	}
	s = strings.TrimSuffix(s, ".git")
	s = strings.TrimRight(s, "/")
	return strings.ToLower(s)
}

func projectKey(name string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(name) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			if b.Len() < 6 {
				b.WriteRune(r)
			}
		}
	}
	if b.Len() == 0 {
		return "TASK"
	}
	return b.String()
}

type Attempt struct {
	ID         string    `json:"id"`
	TaskID     string    `json:"task_id"`
	AttemptNo  int       `json:"attempt_no"`
	AgentID    string    `json:"agent_id,omitempty"`
	Worker     string    `json:"worker,omitempty"`
	Model      string    `json:"model,omitempty"`
	Status     string    `json:"status"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at,omitempty"`
	Branch     string    `json:"branch,omitempty"`
	Commit     string    `json:"commit,omitempty"`
}

type LogEntry struct {
	ID        string    `json:"id"`
	TaskID    string    `json:"task_id"`
	AttemptID string    `json:"attempt_id"`
	Seq       int       `json:"seq"`
	Level     string    `json:"level"`
	Kind      string    `json:"kind"`
	Content   string    `json:"content"`
	CreatedAt time.Time `json:"created_at"`
}
