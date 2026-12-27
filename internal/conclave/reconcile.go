package conclave

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/tracker"
)

type QueueState struct {
	Running   bool           `json:"running"`
	Active    int            `json:"active"`
	Workers   map[string]int `json:"workers,omitempty"`
	Providers map[string]int `json:"providers,omitempty"`
	Waiting   string         `json:"waiting,omitempty"`
	LastError string         `json:"last_error,omitempty"`
	Since     time.Time      `json:"since,omitempty"`
}

type RunningTask struct {
	ID          string     `json:"id"`
	Worker      string     `json:"worker,omitempty"`
	LeaseUntil  *time.Time `json:"lease_until,omitempty"`
	LeaseActive bool       `json:"lease_active"`
}

type QuestionState struct {
	ID     string `json:"id"`
	TaskID string `json:"task_id,omitempty"`
	Status string `json:"status"`
	Title  string `json:"title"`
}

type WorkerState struct {
	ID          string `json:"id"`
	Model       string `json:"model"`
	RetryModel  string `json:"retry_model,omitempty"`
	Configured  bool   `json:"configured"`
	Available   bool   `json:"available"`
	Reason      string `json:"reason,omitempty"`
	Active      int    `json:"active"`
	Limit       int    `json:"limit"`
	Provider    string `json:"provider,omitempty"`
	InstancesOK bool   `json:"instances_ok"`
}

type ProviderState struct {
	Name        string `json:"name"`
	MaxParallel int    `json:"max_parallel,omitempty"`
	Active      int    `json:"active"`
	Available   bool   `json:"available"`
	Reason      string `json:"reason,omitempty"`
}

// ReconcileState is the single read model used by start, restart, question
// answers and retries. Action is one of start, wait, review or stop.
type ReconcileState struct {
	RunID          string          `json:"run_id,omitempty"`
	Phase          domain.RunPhase `json:"phase,omitempty"`
	Action         string          `json:"action"`
	Code           string          `json:"code,omitempty"`
	Reason         string          `json:"reason"`
	Since          time.Time       `json:"since"`
	AllowedActions []string        `json:"allowed_actions"`
	Ready          []string        `json:"ready,omitempty"`
	Running        []RunningTask   `json:"running,omitempty"`
	Review         []string        `json:"review,omitempty"`
	Questions      []QuestionState `json:"questions,omitempty"`
	Failed         []string        `json:"failed,omitempty"`
	NeedsPlanning  []string        `json:"needs_planning,omitempty"`
	Blocked        []string        `json:"blocked,omitempty"`
	Workers        []WorkerState   `json:"workers,omitempty"`
	Providers      []ProviderState `json:"providers,omitempty"`
	Queue          QueueState      `json:"queue"`
}

type reconcileTask struct {
	ID            string
	WorkerID      string
	Complexity    int
	Status        tracker.TaskStatus
	ClaimOwner    string
	ClaimUntil    *time.Time
	ReadyAt       *time.Time
	UpdatedAt     time.Time
	FailureReason string
}

func (s *Service) Reconcile(ctx context.Context) ReconcileState {
	s.mu.Lock()
	run := cloneRun(s.run)
	queueStatus := s.queueStatus
	s.mu.Unlock()
	state := ReconcileState{AllowedActions: []string{}}
	if run == nil {
		state.Action, state.Code, state.Reason = "stop", "no_run", "no active team run"
		return state
	}
	state.RunID, state.Phase = run.ID, run.Phase
	if queueStatus != nil {
		state.Queue = queueStatus()
	}
	if s.tasks != nil && s.tasks.Binding().Status != tracker.BindingLinked {
		binding := s.tasks.Binding()
		state.Action, state.Code, state.Reason = "stop", "project_binding", binding.Message
		state.AllowedActions = []string{}
		return state
	}
	if run.Phase == domain.RunPaused || run.Phase == domain.RunFailed || run.Phase == domain.RunRunning || run.Phase == domain.RunReviewing {
		if err := validateRunWorkspacePaths(run, s.cwd); err != nil {
			state.Action, state.Code, state.Reason = "stop", "stale_paths", err.Error()
			state.AllowedActions = []string{"cancel"}
			return state
		}
	}
	tasks := s.reconcileTasks(ctx, run)
	known := map[string]bool{}
	readySet := map[string]bool{}
	for _, t := range tasks {
		known[t.ID] = true
		switch t.Status {
		case tracker.StatusReady:
			state.Ready = append(state.Ready, t.ID)
			readySet[t.ID] = true
		case tracker.StatusClaimed, tracker.StatusInProgress:
			active := t.ClaimUntil == nil || t.ClaimUntil.After(time.Now())
			state.Running = append(state.Running, RunningTask{ID: t.ID, Worker: t.ClaimOwner, LeaseUntil: t.ClaimUntil, LeaseActive: active})
		case tracker.StatusReview:
			state.Review = append(state.Review, t.ID)
		case tracker.StatusBacklog:
			if t.FailureReason != "" {
				state.Failed = append(state.Failed, t.ID)
			}
		case tracker.StatusNeedsPlanning:
			state.NeedsPlanning = append(state.NeedsPlanning, t.ID)
		case tracker.StatusBlocked:
			state.Blocked = append(state.Blocked, t.ID)
		}
	}
	if s.questions != nil {
		if sets, err := s.questions.List(ctx, ""); err == nil {
			for _, set := range sets {
				if !strings.HasPrefix(set.Status, "pending") {
					continue
				}
				if set.TaskID != "" && !known[set.TaskID] {
					continue
				}
				if set.TaskID == "" && set.SessionID != s.sessionID {
					continue
				}
				state.Questions = append(state.Questions, QuestionState{ID: set.ID, TaskID: set.TaskID, Status: set.Status, Title: set.Title})
			}
		}
	}
	state.Workers, state.Providers = s.reconcileAvailability(state.Queue, tasks, readySet)
	state.Since = reconcileSince(run, tasks, state)
	s.decideReconcile(&state, run, tasks)
	if state.Since.IsZero() {
		if !run.UpdatedAt.IsZero() {
			state.Since = run.UpdatedAt
		} else {
			state.Since = time.Now()
		}
	}
	return state
}

func (s *Service) reconcileTasks(ctx context.Context, run *domain.Run) []reconcileTask {
	if s.tasks != nil {
		if tasks, err := s.tasks.ByBatch(ctx, run.ID); err == nil && len(tasks) > 0 {
			out := make([]reconcileTask, 0, len(tasks))
			for _, t := range tasks {
				out = append(out, reconcileTask{
					ID: t.ID, WorkerID: t.WorkerID, Complexity: t.Complexity, Status: t.Status,
					ClaimOwner: t.ClaimOwner, ClaimUntil: t.ClaimUntil, ReadyAt: t.ReadyAt,
					UpdatedAt: t.UpdatedAt, FailureReason: t.FailureReason,
				})
			}
			return out
		}
	}
	out := make([]reconcileTask, 0, len(run.Tasks))
	for _, t := range run.Tasks {
		id := t.BoardID
		if id == "" {
			id = t.ID
		}
		status := tracker.StatusReady
		switch t.Status {
		case domain.TaskDone:
			status = tracker.StatusDone
		case domain.TaskReview:
			status = tracker.StatusReview
		case domain.TaskBlocked:
			status = tracker.StatusBlocked
		case domain.TaskFailed:
			status = tracker.StatusBacklog
		case domain.TaskNeedsPlanning:
			status = tracker.StatusNeedsPlanning
		case domain.TaskCanceled:
			status = tracker.StatusCancelled
		case domain.TaskRunning:
			status = tracker.StatusInProgress
		}
		out = append(out, reconcileTask{ID: id, WorkerID: t.WorkerID, Complexity: t.Complexity, Status: status, FailureReason: t.Error})
	}
	return out
}

func (s *Service) reconcileAvailability(queue QueueState, tasks []reconcileTask, readySet map[string]bool) ([]WorkerState, []ProviderState) {
	providers := map[string]config.Provider{}
	if s.cfg != nil {
		providers = s.cfg.Providers
	}
	names := make([]string, 0, len(providers))
	for name := range providers {
		names = append(names, name)
	}
	sort.Strings(names)
	providerStates := make([]ProviderState, 0, len(names))
	providerBy := map[string]ProviderState{}
	for _, name := range names {
		p := providers[name]
		ps := ProviderState{Name: name, MaxParallel: p.MaxParallel, Active: queue.Providers[name]}
		ps.Available = ps.MaxParallel <= 0 || ps.Active < ps.MaxParallel
		if !ps.Available {
			ps.Reason = fmt.Sprintf("provider %s is at its parallel limit (%d/%d)", name, ps.Active, ps.MaxParallel)
		}
		providerStates = append(providerStates, ps)
		providerBy[name] = ps
	}
	workerStates := make([]WorkerState, 0, len(s.profile.Workers))
	for _, w := range s.profile.Workers {
		wi := 1
		if w.Instances > 0 {
			wi = w.Instances
		}
		ws := WorkerState{
			ID: w.ID, Model: w.Model, RetryModel: w.RetryModel, Active: queue.Workers[w.ID], Limit: wi,
			InstancesOK: queue.Workers[w.ID] < wi, Configured: true,
		}
		if strings.Contains(w.Model, "/") {
			ws.Provider = strings.SplitN(w.Model, "/", 2)[0]
		}
		switch {
		case s.cfg == nil:
			ws.Configured, ws.Reason = false, "configuration unavailable"
		case strings.TrimSpace(w.Model) == "":
			ws.Configured, ws.Reason = false, fmt.Sprintf("worker %s has no model", w.ID)
		default:
			if resolved, err := s.cfg.ResolveModel(w.Model); err != nil {
				ws.Configured, ws.Reason = false, fmt.Sprintf("worker %s model %q unavailable: %v", w.ID, w.Model, err)
			} else if !resolved.Config.Capabilities.Tools {
				ws.Configured, ws.Reason = false, fmt.Sprintf("worker %s model %q is not compatible: tools capability is disabled", w.ID, w.Model)
			} else if w.RetryModel != "" {
				if resolvedRetry, err := s.cfg.ResolveModel(w.RetryModel); err != nil {
					ws.Configured, ws.Reason = false, fmt.Sprintf("worker %s retry_model %q unavailable: %v", w.ID, w.RetryModel, err)
				} else if !resolvedRetry.Config.Capabilities.Tools {
					ws.Configured, ws.Reason = false, fmt.Sprintf("worker %s retry_model %q is not compatible: tools capability is disabled", w.ID, w.RetryModel)
				}
			}
		}
		if ws.Configured && ws.Reason == "" && ws.Provider != "" {
			if _, ok := providerBy[ws.Provider]; !ok {
				ws.Configured, ws.Reason = false, fmt.Sprintf("worker %s provider %q is not configured", w.ID, ws.Provider)
			}
		}
		if ws.Configured && ws.Reason == "" && !ws.InstancesOK {
			ws.Reason = fmt.Sprintf("worker %s is at its instance limit (%d/%d)", w.ID, ws.Active, wi)
		}
		if ws.Configured && ws.Reason == "" && ws.Provider != "" {
			if ps, ok := providerBy[ws.Provider]; ok && !ps.Available {
				ws.Reason = ps.Reason
			}
		}
		ws.Available = ws.Configured && ws.Reason == ""
		workerStates = append(workerStates, ws)
	}
	return workerStates, providerStates
}

func workerMatchesTask(w config.WorkerConfig, workerID string, complexity int) bool {
	if workerID != "" && workerID != w.ID {
		return false
	}
	if len(w.Complexity) > 0 {
		for _, c := range w.Complexity {
			if c == complexity {
				return true
			}
		}
		return false
	}
	return true
}

func reconcileSince(run *domain.Run, tasks []reconcileTask, state ReconcileState) time.Time {
	consider := func(t time.Time) bool { return !t.IsZero() }
	since := time.Time{}
	add := func(t time.Time) {
		if consider(t) && (since.IsZero() || t.Before(since)) {
			since = t
		}
	}
	relevant := map[string]bool{}
	for _, id := range state.Ready {
		relevant[id] = true
	}
	for _, r := range state.Running {
		relevant[r.ID] = true
	}
	for _, id := range state.Review {
		relevant[id] = true
	}
	for _, id := range state.NeedsPlanning {
		relevant[id] = true
	}
	if len(relevant) == 0 {
		add(run.UpdatedAt)
		return since
	}
	for _, t := range tasks {
		if !relevant[t.ID] {
			continue
		}
		if t.ReadyAt != nil {
			add(*t.ReadyAt)
		}
		add(t.UpdatedAt)
	}
	if since.IsZero() {
		add(run.UpdatedAt)
	}
	return since
}

func (s *Service) decideReconcile(state *ReconcileState, run *domain.Run, tasks []reconcileTask) {
	set := func(action, code, reason string, allowed ...string) {
		state.Action, state.Code, state.Reason = action, code, reason
		if allowed == nil {
			allowed = []string{}
		}
		state.AllowedActions = allowed
	}
	switch run.Phase {
	case domain.RunApproval:
		set("wait", "approval", "plan is awaiting approval", "approve", "cancel")
		return
	case domain.RunCompleted:
		set("stop", "completed", "run completed", "apply")
		return
	case domain.RunCancelled:
		set("stop", "cancelled", "run cancelled")
		return
	case domain.RunFailed:
		reason := strings.TrimSpace(run.Error)
		if reason == "" {
			reason = "run failed"
		}
		set("stop", "failed", reason, "retry_review", "cancel")
		return
	case domain.RunPaused:
		if strings.HasPrefix(strings.TrimSpace(run.Error), "server restarted") {
			set("start", "restart", "server restarted while the run was active; ready work can continue", "resume", "cancel")
			return
		}
		reason := strings.TrimSpace(run.Error)
		if reason == "" {
			reason = "run paused; resume to continue"
		}
		set("wait", "paused", reason, "resume", "cancel")
		return
	}
	if len(state.NeedsPlanning) > 0 {
		set("wait", "needs_planning", fmt.Sprintf("task %s needs planning: split it into child tasks or return it to Ready", state.NeedsPlanning[0]), "open_board", "resume", "cancel")
		return
	}
	if len(state.Questions) > 0 {
		set("wait", "questions", fmt.Sprintf("awaiting answers to %d question(s) for this run", len(state.Questions)), "answer_questions", "pause", "cancel")
		return
	}
	activeRunning := 0
	expired := 0
	for _, r := range state.Running {
		if r.LeaseActive {
			activeRunning++
		} else {
			expired++
		}
	}
	// Ready and running work determines whether the queue should start.
	if len(state.Ready) > 0 || activeRunning > 0 || expired > 0 {
		canConfigure := false
		hasFreeSlot := false
		missingModel := false
		var reasons []string
		workersByID := map[string]WorkerState{}
		for _, ws := range state.Workers {
			workersByID[ws.ID] = ws
		}
		for _, t := range tasks {
			if t.Status != tracker.StatusReady {
				continue
			}
			for _, w := range s.profile.Workers {
				ws := workersByID[w.ID]
				if ws.Configured && workerMatchesTask(w, t.WorkerID, t.Complexity) {
					canConfigure = true
					if ws.Available {
						hasFreeSlot = true
					}
				}
			}
		}
		for _, ws := range state.Workers {
			if !ws.Configured && ws.Reason != "" {
				reasons = append(reasons, ws.Reason)
				if strings.Contains(ws.Reason, "model") || strings.Contains(ws.Reason, "provider") || strings.Contains(ws.Reason, "configuration") {
					missingModel = true
				}
			}
		}
		if len(state.Ready) > 0 && !canConfigure {
			reason := "no available worker for ready tasks"
			if len(s.profile.Workers) == 0 {
				reason = "no worker profiles configured"
			} else if len(reasons) > 0 {
				reason = "no available worker: " + strings.Join(reasons, "; ")
			} else {
				reason = fmt.Sprintf("no available worker matches ready task(s): %s", strings.Join(state.Ready, ", "))
			}
			code := "no_worker"
			if missingModel {
				code = "missing_model"
			}
			allowed := []string{"open_settings", "resume", "cancel"}
			if code == "no_worker" {
				allowed = []string{"open_settings", "cancel"}
			}
			set("stop", code, reason, allowed...)
			return
		}
		if expired > 0 && activeRunning == 0 && len(state.Ready) == 0 {
			if !state.Queue.Running {
				set("start", "expired_lease", "expired lease can be reclaimed by the queue", "pause", "cancel")
			} else {
				set("wait", "expired_lease", "queue is reclaiming an expired lease", "pause", "cancel")
			}
			return
		}
		if len(state.Ready) > 0 && !hasFreeSlot {
			reason := fmt.Sprintf("waiting for a free worker slot for %d ready task(s)", len(state.Ready))
			for _, ws := range state.Workers {
				if ws.Configured && ws.Reason != "" {
					reason = ws.Reason
					break
				}
			}
			set("wait", "slots", reason, "pause", "cancel")
			return
		}
		if len(state.Ready) > 0 && !state.Queue.Running {
			set("start", "ready", fmt.Sprintf("%d ready task(s) can run", len(state.Ready)), "pause", "cancel")
			return
		}
		if activeRunning > 0 {
			set("wait", "running", fmt.Sprintf("%d task(s) running with active lease", activeRunning), "pause", "cancel")
			return
		}
		set("wait", "slots", fmt.Sprintf("waiting for a free worker slot for %d ready task(s)", len(state.Ready)), "pause", "cancel")
		return
	}
	if len(state.Review) > 0 {
		set("review", "review", fmt.Sprintf("%d task(s) awaiting review", len(state.Review)), "pause", "cancel")
		return
	}
	if len(state.Failed) > 0 {
		set("stop", "failed_tasks", fmt.Sprintf("task %s failed; replace it or cancel the requirement with a reason", state.Failed[0]), "retry_review", "cancel")
		return
	}
	if len(state.Blocked) > 0 {
		set("stop", "blocked", fmt.Sprintf("task %s is blocked; resolve its blockers first", state.Blocked[0]), "open_board", "cancel")
		return
	}
	set("review", "finish", "all tasks are terminal; the review can finish the run", "pause", "cancel")
}
