package conclave

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/texhik/conclave/internal/agent"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/jobs"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/mcp"
	"github.com/texhik/conclave/internal/pathx"
	"github.com/texhik/conclave/internal/prompt"
	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tools"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/usage"
	"github.com/texhik/conclave/internal/verify"
)

type ClientFactory func(ref string) (llm.Client, llm.Model, error)

type Deps struct {
	Config       *config.Config
	Profile      config.Profile
	ProfileName  string
	Store        *store.Store
	Bus          *event.Bus
	SessionID    string
	Cwd          string
	Client       ClientFactory
	MCP          *mcp.Manager
	Jobs         *jobs.Manager
	Tasks        *tracker.Service
	Usage        *usage.Service
	Questions    *questions.Service
	StartQueue   func(context.Context) error
	PauseQueue   func()
	QueueStatus  func() QueueState
	HoldDispatch func() func()
}

type Service struct {
	cfg          *config.Config
	profile      config.Profile
	profileName  string
	store        *store.Store
	bus          *event.Bus
	sessionID    string
	cwd          string
	client       ClientFactory
	mcp          *mcp.Manager
	jobs         *jobs.Manager
	tasks        *tracker.Service
	usage        *usage.Service
	questions    *questions.Service
	startQueue   func(context.Context) error
	pauseQueue   func()
	queueStatus  func() QueueState
	holdDispatch func() func()

	mu            sync.Mutex
	run           *domain.Run
	pendingPlan   *domain.Plan
	messages      []domain.Message
	busy          bool
	running       bool
	watching      bool
	watchSeq      uint64
	finishFlag    bool
	newPool       bool
	planSubmitted bool
	stopTurn      bool
	earlyReview   bool
	earlyHold     func()
	lastSummary   string
	pausedSince   time.Time
	pausedReason  string
	cancel        context.CancelFunc
	runIDValue    atomic.Value
}

type Snapshot struct {
	WorkerAccess  map[string]config.WorkerAccess `json:"worker_access,omitempty"`
	Run           *domain.Run                    `json:"run"`
	PendingPlan   *domain.Plan                   `json:"pending_plan,omitempty"`
	Messages      []domain.Message               `json:"messages,omitempty"`
	Busy          bool                           `json:"busy"`
	Running       bool                           `json:"running"`
	MasterModel   string                         `json:"master_model"`
	MasterEffort  string                         `json:"master_effort"`
	MasterContext int                            `json:"master_context"`
}

func New(deps Deps) *Service {
	master := deps.Profile.Master.Model
	if master == "" {
		master = deps.Profile.Agent.Model
	}
	profileName := strings.TrimSpace(deps.ProfileName)
	if profileName == "" {
		profileName = "default"
	}
	s := &Service{
		cfg: deps.Config, profile: deps.Profile, profileName: profileName, store: deps.Store, bus: deps.Bus,
		sessionID: deps.SessionID, cwd: deps.Cwd, client: deps.Client, mcp: deps.MCP, jobs: deps.Jobs, tasks: deps.Tasks, usage: deps.Usage, questions: deps.Questions, startQueue: deps.StartQueue, pauseQueue: deps.PauseQueue, queueStatus: deps.QueueStatus, holdDispatch: deps.HoldDispatch,
		run: &domain.Run{
			ID: domain.NewID("run"), SessionID: deps.SessionID,
			Phase: domain.RunPlanning, Iteration: 0,
			MaxIterations: deps.Profile.Limits.MaxIterations,
			CreatedAt:     time.Now(), UpdatedAt: time.Now(),
		},
	}
	if deps.Store != nil {
		if runs, err := deps.Store.ListRuns(context.Background(), deps.SessionID, 20); err == nil {
			for _, candidate := range runs {
				// Ignore empty runs left behind by a previous server start.
				if len(candidate.Tasks) == 0 && candidate.Plan == nil && candidate.Goal == "" && candidate.Usage.Requests == 0 {
					continue
				}
				s.run = candidate
				break
			}
		}
	}
	if s.run.MaxIterations <= 0 {
		s.run.MaxIterations = 6
	}
	if s.run.Phase == domain.RunApproval {
		if s.run.Plan == nil {
			s.run.Plan = s.recoverPendingPlan(s.run.ID)
		}
		if s.run.Plan != nil {
			s.pendingPlan = s.run.Plan
		}
	}
	if s.run.Phase == domain.RunRunning || s.run.Phase == domain.RunReviewing {
		restartStart := s.run.UpdatedAt
		s.run.Phase = domain.RunPaused
		s.run.Error = "server restarted; resume the run to continue"
		s.save()
		if deps.Usage != nil {
			now := time.Now()
			if restartStart.IsZero() || !now.After(restartStart) {
				restartStart = now
			}
			_ = deps.Usage.AddSpan(context.Background(), domain.MetricSpan{
				Kind: "interval", Name: "paused", RunID: s.run.ID, SessionID: deps.SessionID,
				Reason: "server_restart", StartedAt: restartStart, EndedAt: now,
				DurationMS: now.Sub(restartStart).Milliseconds(),
			})
			s.pausedSince, s.pausedReason = now, "server_restart"
		}
	} else if s.run.Phase == domain.RunPaused && s.pausedSince.IsZero() && !s.run.UpdatedAt.IsZero() {
		s.pausedSince, s.pausedReason = s.run.UpdatedAt, "paused"
	}
	s.runIDValue.Store(s.run.ID)
	if deps.Store != nil {
		if sess, err := deps.Store.LoadSession(context.Background(), deps.SessionID); err == nil && sess != nil {
			s.messages = append([]domain.Message(nil), sess.ConclaveMessages...)
		}
	}
	return s
}

// recoverPendingPlan rebuilds the approval preview from Board tasks created by
// submit_plan before the plan itself was persisted in the run record.
func (s *Service) recoverPendingPlan(runID string) *domain.Plan {
	if s.tasks == nil || runID == "" {
		return nil
	}
	tasks, err := s.tasks.List(context.Background(), tracker.Filter{Limit: 1000})
	if err != nil {
		return nil
	}
	plan := &domain.Plan{Goal: s.run.Goal}
	for _, bt := range tasks {
		if bt.Context != "Conclave run "+runID {
			continue
		}
		if bt.Status != tracker.StatusBacklog && bt.Status != tracker.StatusReady {
			continue
		}
		plan.Tasks = append(plan.Tasks, domain.Task{
			ID: bt.ID, BoardID: bt.ID, Title: bt.Title, Spec: bt.Description,
			Complexity: bt.Complexity, Priority: bt.Priority, Acceptance: bt.Acceptance,
			DependsOn: bt.DependsOn, WriteScope: bt.WriteScope, Kind: bt.Kind, WorkerID: bt.WorkerID,
			Status: domain.TaskPending,
		})
	}
	if len(plan.Tasks) == 0 {
		return nil
	}
	return plan
}

func (s *Service) Busy() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.busy || s.running
}

func (s *Service) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

func (s *Service) requestTurnStop() {
	s.mu.Lock()
	s.stopTurn = true
	s.mu.Unlock()
}

func (s *Service) resetTurnStop() {
	s.mu.Lock()
	s.stopTurn = false
	s.mu.Unlock()
}

func (s *Service) consumeTurnStop() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	stop := s.stopTurn
	s.stopTurn = false
	return stop
}

func (s *Service) recordUsage(rec domain.UsageRecord, agentID string) {
	if s.usage == nil {
		return
	}
	source := "worker"
	if agentID == "master" {
		source = "master"
	} else if agentID == "master-review" {
		source = "reviewer"
	}
	runID := rec.RunID
	if runID == "" {
		runID = s.runID()
	}
	_ = s.usage.Add(context.Background(), usage.Record{
		RunID: runID, Pool: rec.Pool, SessionID: s.sessionID, TaskID: rec.TaskID, AttemptID: rec.AttemptID, AgentID: agentID,
		Provider: rec.Provider, Model: rec.Model, Source: source,
		Step: rec.Step, RequestID: rec.RequestID, Effort: rec.Effort, Profile: rec.Profile, ProfileVersion: rec.ProfileVersion,
		StartedAt: rec.StartedAt, DurationMS: rec.DurationMS, SlotWaitMS: rec.SlotWaitMS, FirstTokenMS: rec.FirstTokenMS,
		Outcome: rec.Outcome, RetryReason: rec.RetryReason, ParentStep: rec.ParentStep, TransportRetries: rec.TransportRetries,
		InputTokens: rec.InputTokens, OutputTokens: rec.OutputTokens,
		CachedTokens: rec.CachedTokens, ReasoningTokens: rec.ReasoningTokens,
		Requests: rec.Requests, LastContext: rec.LastContext, ContextWindow: rec.ContextWindow,
	})
}

func (s *Service) recordSpans(spans []domain.MetricSpan) {
	if s.usage == nil {
		return
	}
	for _, sp := range spans {
		if sp.RunID == "" {
			sp.RunID = s.runID()
		}
		if sp.SessionID == "" {
			sp.SessionID = s.sessionID
		}
		_ = s.usage.AddSpan(context.Background(), sp)
	}
}

func (s *Service) profileLabel() string {
	if strings.TrimSpace(s.profileName) != "" {
		return s.profileName
	}
	return "default"
}

func (s *Service) Messages() []domain.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]domain.Message(nil), s.messages...)
}

func (s *Service) persistMessagesLocked(draft *domain.Session) error {
	if s.store == nil {
		return nil
	}
	sess, err := s.store.LoadSession(context.Background(), s.sessionID)
	if errors.Is(err, store.ErrSessionNotFound) {
		sess = &domain.Session{ID: s.sessionID, Cwd: s.cwd, Mode: domain.ModeConclave, CreatedAt: time.Now(), Model: s.profile.Agent.Model}
		if draft != nil {
			*sess = *draft
		}
	} else if err != nil {
		return err
	}
	sess.ConclaveMessages = append([]domain.Message(nil), s.messages...)
	sess.UpdatedAt = time.Now()
	return s.store.SaveSession(context.Background(), sess)
}

func (s *Service) persistMessages() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.persistMessagesLocked(nil)
}

func (s *Service) Revert(keep int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.busy || s.running {
		return fmt.Errorf("team is busy")
	}
	if keep < 0 {
		keep = 0
	}
	if keep > len(s.messages) {
		keep = len(s.messages)
	}
	s.messages = append([]domain.Message(nil), s.messages[:keep]...)
	return s.persistMessagesLocked(nil)
}

func (s *Service) RegenerateAt(ctx context.Context, index int) error {
	s.mu.Lock()
	if s.busy || s.running {
		s.mu.Unlock()
		return fmt.Errorf("team is busy")
	}
	if index < 0 {
		for i := len(s.messages) - 1; i >= 0; i-- {
			if s.messages[i].Role == domain.RoleUser {
				index = i
				break
			}
		}
	}
	if index < 0 || index >= len(s.messages) {
		s.mu.Unlock()
		return fmt.Errorf("no message to regenerate")
	}
	s.messages = append([]domain.Message(nil), s.messages[:index]...)
	if err := s.persistMessagesLocked(nil); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	return s.Send(ctx, "Regenerate the last response from the current context. Do not restart completed work.")
}

func (s *Service) Regenerate(ctx context.Context) error {
	s.mu.Lock()
	if s.busy || s.running {
		s.mu.Unlock()
		return fmt.Errorf("conclave is busy")
	}
	idx := -1
	var prompt string
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].Role == domain.RoleUser {
			idx = i
			prompt = s.messages[i].Content
			break
		}
	}
	if idx < 0 {
		s.mu.Unlock()
		return fmt.Errorf("no user message to regenerate")
	}
	s.messages = append([]domain.Message(nil), s.messages[:idx]...)
	if err := s.persistMessagesLocked(nil); err != nil {
		s.mu.Unlock()
		return err
	}
	s.mu.Unlock()
	return s.Send(ctx, prompt)
}

func (s *Service) MasterModel() string {
	if s.profile.Master.Model != "" {
		return s.profile.Master.Model
	}
	return s.profile.Agent.Model
}

func (s *Service) originalUserRequest() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, m := range s.messages {
		if m.Role == domain.RoleUser && strings.TrimSpace(m.Content) != "" {
			return m.Content
		}
	}
	return ""
}

func (s *Service) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	run := cloneRun(s.run)
	var plan *domain.Plan
	if s.pendingPlan != nil {
		p := *s.pendingPlan
		plan = &p
	}
	msgs := append([]domain.Message(nil), s.messages...)
	effort := s.profile.Master.Effort
	if effort == "" {
		effort = "high"
	}
	contextLimit := 0
	if m, err := s.cfg.ResolveModel(s.MasterModel()); err == nil {
		contextLimit = m.Config.Context
	}
	access := map[string]config.WorkerAccess{}
	if plan != nil {
		for _, w := range s.profile.Workers {
			access[w.ID] = w.Access(s.cfg.Permissions)
		}
	}
	return Snapshot{WorkerAccess: access, Run: run, PendingPlan: plan, Messages: msgs, Busy: s.busy, Running: s.running, MasterModel: s.MasterModel(), MasterEffort: effort, MasterContext: contextLimit}
}

func (s *Service) Send(ctx context.Context, text string) error {
	return s.SendWithDraft(ctx, text, nil)
}

// SendWithDraft persists a new session together with its first user message.
func (s *Service) SendWithDraft(ctx context.Context, text string, draft *domain.Session) error {
	s.mu.Lock()
	if s.busy || s.running {
		s.mu.Unlock()
		return fmt.Errorf("team is busy; wait for the current step or pause the run")
	}
	if s.run.Phase == domain.RunCompleted || s.run.Phase == domain.RunCancelled || s.run.Phase == domain.RunFailed {
		newRun := &domain.Run{
			ID: domain.NewID("run"), SessionID: s.sessionID, Phase: domain.RunPlanning,
			MaxIterations: s.profile.Limits.MaxIterations, CreatedAt: time.Now(), UpdatedAt: time.Now(),
		}
		if newRun.MaxIterations <= 0 {
			newRun.MaxIterations = 6
		}
		s.run = newRun
		s.runIDValue.Store(newRun.ID)
		s.pendingPlan = nil
	}
	s.busy = true
	s.messages = append(s.messages, domain.Message{ID: domain.NewID("msg"), Role: domain.RoleUser, Content: text, CreatedAt: time.Now()})
	history := append([]domain.Message(nil), s.messages...)
	saveErr := s.persistMessagesLocked(draft)
	if saveErr != nil {
		s.messages = s.messages[:len(s.messages)-1]
		s.busy = false
		s.mu.Unlock()
		return saveErr
	}
	masterRef := s.MasterModel()
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.busy = false
		s.mu.Unlock()
	}()

	client, model, err := s.client(masterRef)
	if err != nil {
		return err
	}
	reg := tools.ReadOnly()
	tools.AddWebSearch(reg, s.cfg.Search)
	reg.Add(submitPlanTool{svc: s})
	if s.tasks != nil {
		reg.Add(listTasksTool{tr: s.tasks})
		reg.Add(commentTaskTool{tr: s.tasks})
	}
	reg.Add(listWorkersTool{profile: s.profile})
	if s.questions != nil {
		reg.Add(questions.AskTool{Svc: s.questions})
	}
	effort := s.profile.Master.Effort
	if effort == "" {
		effort = "high"
	}
	system := prompt.Build(s.cfg, s.profile, domain.ModeConclave, s.cwd,
		"Call submit_plan ONCE when the task DAG is ready. After submit_plan succeeds, stop calling tools and reply with a short plan summary. The user must approve the plan before workers start.")
	streamed := false
	s.resetTurnStop()
	rt := agent.New(agent.Config{
		AgentID: "master", SessionID: s.sessionID, RunID: s.runID(), AttemptID: domain.NewID("att"), Pool: "planning",
		ProfileName: s.profileLabel(), ProfileVersion: config.ProfileVersion(s.profile),
		Model: model, Client: client, System: system, Effort: effort, MaxSteps: s.profile.Master.MaxSteps,
		Cwd: s.cwd, Mode: domain.ModePlan, Tools: reg, Events: s.bus,
		Permissions: tools.Env{Cwd: s.cwd, Mode: domain.ModePlan, Permissions: s.cfg.Permissions},
		OnMessage: func(msg domain.Message) {
			streamed = true
			s.mu.Lock()
			s.messages = append(s.messages, msg)
			_ = s.persistMessagesLocked(nil) // Retried and checked at the end of the turn.
			s.mu.Unlock()
		},
		StopAfterTools: func([]domain.Message) bool { return s.consumeTurnStop() },
	})
	res, err := rt.Run(ctx, history)
	s.mu.Lock()
	if !streamed {
		s.messages = append(s.messages, res.Messages...)
	}
	s.run.Usage.Add(res.Usage)
	for _, rec := range res.Records {
		s.run.Ledger.Add(rec)
		s.recordUsage(rec, rec.AgentID)
	}
	s.recordSpans(res.Spans)
	if s.pendingPlan != nil && s.run.Phase == domain.RunPlanning {
		s.run.Phase = domain.RunApproval
	}
	s.mu.Unlock()
	err = errors.Join(err, s.persistMessages())
	s.save()
	if err != nil {
		if ctx.Err() == nil {
			s.publish("run.error", err.Error(), nil)
		}
		return err
	}
	s.publish("run.phase_changed", "", map[string]any{"phase": s.runPhase(), "run_id": s.runID()})
	return nil
}

func cleanupTaskCheckpoint(cwd, taskID string) {
	if strings.TrimSpace(cwd) == "" || strings.TrimSpace(taskID) == "" {
		return
	}
	root := filepath.Join(cwd, ".conclave", "board")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	name := strings.NewReplacer("/", "_", "\\", "_", ":", "_").Replace(taskID) + ".resume.json"
	for _, entry := range entries {
		if entry.IsDir() {
			_ = os.Remove(filepath.Join(root, entry.Name(), name))
		}
	}
}

func (s *Service) beginEarlyReview() {
	s.mu.Lock()
	s.earlyReview = true
	s.earlyHold = nil
	s.mu.Unlock()
}

func (s *Service) endEarlyReview() {
	s.mu.Lock()
	release := s.earlyHold
	s.earlyHold = nil
	s.earlyReview = false
	s.mu.Unlock()
	if release != nil {
		release()
	}
}

// acquireDecisionHoldLocked gates new queue claims once an early branch review
// approves a task and before its merge is applied. Running workers continue.
func (s *Service) acquireDecisionHoldLocked() {
	if !s.earlyReview || s.earlyHold != nil || s.holdDispatch == nil {
		return
	}
	s.earlyHold = s.holdDispatch()
}

func (s *Service) ensureQueue(ctx context.Context) error {
	if s.startQueue == nil {
		return nil
	}
	if err := s.startQueue(ctx); err != nil && !errors.Is(err, domain.ErrAlreadyRunning) {
		return err
	}
	return nil
}

func (s *Service) launchWatcher(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.watching {
		return fmt.Errorf("team watcher is %w", domain.ErrAlreadyRunning)
	}
	s.watchSeq++
	seq := s.watchSeq
	runCtx, cancel := context.WithCancel(ctx)
	s.cancel = cancel
	s.watching = true
	s.running = true
	go s.watchBatch(runCtx, seq)
	return nil
}

func (s *Service) pauseRun(reason string) {
	if s.pauseQueue != nil {
		s.pauseQueue()
	}
	s.mu.Lock()
	if s.run != nil {
		s.run.Phase = domain.RunPaused
		s.run.Error = reason
		if s.pausedSince.IsZero() {
			s.pausedSince, s.pausedReason = time.Now(), reason
		}
	}
	s.running = false
	s.mu.Unlock()
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunPaused, "error": reason})
}

// Wake re-evaluates a run after an external event such as a question answer.
// It is safe to call when nothing changed; already running queues/watchers are
// treated as a benign idempotent result.
func (s *Service) Wake(ctx context.Context) error {
	state := s.Reconcile(ctx)
	if state.Action != "start" {
		return nil
	}
	if err := s.ensureQueue(ctx); err != nil {
		return err
	}
	if state.Phase == domain.RunRunning {
		if err := s.launchWatcher(ctx); err != nil && !errors.Is(err, domain.ErrAlreadyRunning) {
			return err
		}
	}
	return nil
}

func (s *Service) Approve(ctx context.Context) error {
	s.mu.Lock()
	if s.busy {
		s.mu.Unlock()
		return fmt.Errorf("master is still finishing the plan; wait for it to stop before approving")
	}
	if s.run == nil || s.pendingPlan == nil {
		s.mu.Unlock()
		return fmt.Errorf("no plan to approve; ask the master to produce one")
	}
	if s.run.Phase != domain.RunApproval {
		s.mu.Unlock()
		return fmt.Errorf("run is not awaiting approval (phase: %s)", s.run.Phase)
	}
	if err := validateRunWorkspacePaths(s.run, s.cwd); err != nil {
		s.mu.Unlock()
		return err
	}
	plan := *s.pendingPlan
	s.pendingPlan = nil
	s.run.Plan = &plan
	s.run.Goal = plan.Goal
	s.run.Tasks = append([]domain.Task(nil), plan.Tasks...)
	normalizeTasks(s.run.Tasks)
	s.run.Phase = domain.RunRunning
	s.run.Error = ""
	runID := s.run.ID
	s.mu.Unlock()
	s.save()
	s.publish("plan.approved", "", plan)
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunRunning, "run_id": runID})
	if s.tasks != nil && s.startQueue != nil {
		if err := s.prepareWorkspace(ctx, gitx.Repo{Dir: s.cwd}); err != nil {
			s.fail("prepare workspace: " + err.Error())
			return err
		}
		ids := make([]string, 0, len(plan.Tasks))
		for _, t := range plan.Tasks {
			if t.BoardID != "" {
				ids = append(ids, t.BoardID)
			}
		}
		if err := s.setPendingTaskBases(ctx); err != nil {
			s.fail("set task base: " + err.Error())
			return err
		}
		if err := s.tasks.AssignBatch(ctx, ids, runID); err != nil {
			s.fail("assign batch: " + err.Error())
			return err
		}
		if err := s.ensureQueue(ctx); err != nil {
			s.fail("cannot start queue: " + err.Error())
			return fmt.Errorf("start queue: %w", err)
		}
		if err := s.launchWatcher(ctx); err != nil && !errors.Is(err, domain.ErrAlreadyRunning) {
			s.fail("cannot start team watcher: " + err.Error())
			return err
		}
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.running = true
	s.mu.Unlock()
	go s.execute(runCtx)
	return nil
}

func (s *Service) Pause() error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return fmt.Errorf("run is not active")
	}
	cancel := s.cancel
	pauseQueue := s.pauseQueue
	runID := s.run.ID
	s.run.Phase = domain.RunPaused
	s.running = false
	if s.pausedSince.IsZero() {
		s.pausedSince, s.pausedReason = time.Now(), "user_pause"
	}
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if pauseQueue != nil {
		pauseQueue()
	}
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunPaused, "run_id": runID})
	return nil
}

func (s *Service) Resume(ctx context.Context) error {
	s.mu.Lock()
	if s.run == nil || s.run.Phase != domain.RunPaused {
		s.mu.Unlock()
		return fmt.Errorf("run is not paused")
	}
	if s.watching || s.running {
		s.mu.Unlock()
		return fmt.Errorf("run is %w", domain.ErrAlreadyRunning)
	}
	if err := validateRunWorkspacePaths(s.run, s.cwd); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.tasks != nil && s.tasks.Binding().Status != tracker.BindingLinked {
		s.mu.Unlock()
		return tracker.ErrProjectBindingNeeded
	}
	runID := s.run.ID
	var pausedSpan *domain.MetricSpan
	if !s.pausedSince.IsZero() {
		now := time.Now()
		pausedSpan = &domain.MetricSpan{
			Kind: "interval", Name: "paused", RunID: runID, SessionID: s.sessionID, Reason: s.pausedReason,
			StartedAt: s.pausedSince, EndedAt: now, DurationMS: now.Sub(s.pausedSince).Milliseconds(),
		}
		s.pausedSince, s.pausedReason = time.Time{}, ""
	}
	for i := range s.run.Tasks {
		if s.run.Tasks[i].Status == domain.TaskRunning || s.run.Tasks[i].Status == domain.TaskQueued {
			s.run.Tasks[i].Status = domain.TaskPending
		}
	}
	s.run.Phase = domain.RunRunning
	s.run.Error = ""
	s.mu.Unlock()
	if pausedSpan != nil && s.usage != nil {
		_ = s.usage.AddSpan(ctx, *pausedSpan)
	}
	s.save()
	if s.tasks != nil && s.startQueue != nil {
		var ids []string
		for _, t := range s.run.Tasks {
			if t.BoardID == "" {
				continue
			}
			bt, err := s.tasks.Get(context.Background(), t.BoardID)
			if err == nil && bt.Status == tracker.StatusReady {
				ids = append(ids, t.BoardID)
			}
		}
		if len(ids) > 0 {
			if err := s.tasks.AssignBatch(context.Background(), ids, runID); err != nil {
				s.rollbackResume(err)
				return err
			}
		}
		if err := s.ensureQueue(context.Background()); err != nil {
			s.rollbackResume(err)
			return fmt.Errorf("start queue: %w", err)
		}
		if err := s.launchWatcher(ctx); err != nil && !errors.Is(err, domain.ErrAlreadyRunning) {
			s.rollbackResume(err)
			return err
		}
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.running = true
	s.mu.Unlock()
	go s.execute(runCtx)
	return nil
}

func (s *Service) rollbackResume(err error) {
	s.mu.Lock()
	if s.run != nil {
		s.run.Phase = domain.RunPaused
		s.run.Error = "cannot start queue: " + err.Error()
		if s.pausedSince.IsZero() {
			s.pausedSince, s.pausedReason = time.Now(), "resume_failed"
		}
	}
	s.running = false
	s.cancel = nil
	s.mu.Unlock()
	s.save()
}

// RetryReview restarts the master review after a failed run and ensures the
// queue is running for any ready work.
func (s *Service) RetryReview(ctx context.Context) error {
	s.mu.Lock()
	if s.busy || s.running || s.watching {
		s.mu.Unlock()
		return fmt.Errorf("conclave is busy")
	}
	if s.run == nil || len(s.run.Tasks) == 0 {
		s.mu.Unlock()
		return fmt.Errorf("run has no tasks to review")
	}
	if s.run.Phase != domain.RunFailed && s.run.Phase != domain.RunPaused {
		s.mu.Unlock()
		return fmt.Errorf("run is not failed or paused (phase: %s)", s.run.Phase)
	}
	if err := validateRunWorkspacePaths(s.run, s.cwd); err != nil {
		s.mu.Unlock()
		return err
	}
	if s.tasks != nil && s.tasks.Binding().Status != tracker.BindingLinked {
		s.mu.Unlock()
		return tracker.ErrProjectBindingNeeded
	}
	s.run.Phase = domain.RunRunning
	s.run.Error = ""
	runID := s.run.ID
	s.mu.Unlock()
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunRunning, "run_id": runID})
	if err := s.ensureQueue(ctx); err != nil {
		s.rollbackResume(err)
		return fmt.Errorf("start queue: %w", err)
	}
	if err := s.launchWatcher(ctx); err != nil && !errors.Is(err, domain.ErrAlreadyRunning) {
		s.rollbackResume(err)
		return err
	}
	return nil
}

// AdoptOrphanReviewTasks is an explicit recovery action for unowned Review
// tasks. Normal RetryReview and claims never attach tasks from another run or
// the manual Board.
func (s *Service) AdoptOrphanReviewTasks(ctx context.Context) (int, error) {
	if s.tasks == nil {
		return 0, fmt.Errorf("task tracker unavailable")
	}
	review, err := s.tasks.List(ctx, tracker.Filter{Status: []tracker.TaskStatus{tracker.StatusReview}, Limit: 1000})
	if err != nil {
		return 0, err
	}
	adopted := 0
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return 0, nil
	}
	known := map[string]bool{}
	for _, t := range s.run.Tasks {
		if t.BoardID != "" {
			known[t.BoardID] = true
		}
	}
	for _, bt := range review {
		if known[bt.ID] || bt.RunID != "" || bt.BatchID != "" {
			continue
		}
		if err := s.tasks.AdoptRunMembership(ctx, bt.ID, s.run.ID); err != nil {
			continue
		}
		s.run.Tasks = append(s.run.Tasks, domain.Task{
			ID: bt.ID, BoardID: bt.ID, Title: bt.Title, Spec: bt.Description,
			Complexity: bt.Complexity, Priority: bt.Priority, Kind: bt.Kind, WorkerID: bt.WorkerID,
			Status: domain.TaskReview, ReplacesTaskID: bt.ReplacesTaskID,
		})
		adopted++
	}
	return adopted, nil
}

func (s *Service) Cancel() error {
	s.mu.Lock()
	cancel := s.cancel
	pauseQueue := s.pauseQueue
	if s.run != nil {
		for i := range s.run.Tasks {
			if s.run.Tasks[i].Status == domain.TaskRunning || s.run.Tasks[i].Status == domain.TaskQueued || s.run.Tasks[i].Status == domain.TaskPending {
				s.run.Tasks[i].Status = domain.TaskCanceled
			}
		}
		s.run.Phase = domain.RunCancelled
	}
	s.running = false
	s.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if pauseQueue != nil {
		pauseQueue()
	}
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunCancelled})
	return nil
}

func (s *Service) submitPlan(ctx context.Context, plan domain.Plan) error {
	if len(plan.Tasks) == 0 {
		return fmt.Errorf("plan has no tasks")
	}
	s.mu.Lock()
	run := cloneRun(s.run)
	if run == nil {
		s.mu.Unlock()
		return fmt.Errorf("run is not initialized")
	}
	if s.earlyReview {
		s.mu.Unlock()
		return fmt.Errorf("an early branch review is in progress; submit a follow-up plan only after the current batch is terminal")
	}
	if run.Phase == domain.RunApproval && s.pendingPlan != nil {
		s.mu.Unlock()
		return fmt.Errorf("a plan is already awaiting approval; do not submit another plan")
	}
	if s.planSubmitted {
		s.mu.Unlock()
		return fmt.Errorf("a follow-up plan has already been submitted; wait for it to run")
	}
	followUp := run.Phase == domain.RunRunning || run.Phase == domain.RunReviewing
	if !followUp && run.Phase != domain.RunPlanning && run.Phase != domain.RunApproval {
		s.mu.Unlock()
		return fmt.Errorf("cannot submit a plan in phase %s", run.Phase)
	}
	if followUp && run.MaxIterations > 0 && run.Iteration+1 >= run.MaxIterations {
		s.mu.Unlock()
		return fmt.Errorf("maximum iterations reached (%d); finish the current work", run.MaxIterations)
	}
	s.mu.Unlock()
	if err := s.validatePlan(&plan); err != nil {
		return err
	}
	if err := preparePlanReplacements(run, &plan); err != nil {
		return err
	}
	annotatePlanPreview(&plan, s.profile)
	runID := run.ID
	if s.tasks != nil {
		var ctxText strings.Builder
		fmt.Fprintf(&ctxText, "Conclave run %s", runID)
		teamGoal := run.OriginalGoal
		if teamGoal == "" {
			teamGoal = plan.Goal
		}
		if strings.TrimSpace(teamGoal) != "" {
			fmt.Fprintf(&ctxText, "\n\nTeam goal:\n%s", strings.TrimSpace(teamGoal))
		}
		if strings.TrimSpace(plan.Goal) != "" && plan.Goal != teamGoal {
			fmt.Fprintf(&ctxText, "\n\nPool goal:\n%s", strings.TrimSpace(plan.Goal))
		}
		if len(run.OriginalAcceptance) > 0 {
			ctxText.WriteString("\n\nOriginal acceptance criteria:\n- ")
			ctxText.WriteString(strings.Join(run.OriginalAcceptance, "\n- "))
		}
		if len(plan.Acceptance) > 0 {
			ctxText.WriteString("\n\nPool acceptance criteria:\n- ")
			ctxText.WriteString(strings.Join(plan.Acceptance, "\n- "))
		}
		if len(run.OriginalConstraints) > 0 {
			ctxText.WriteString("\n\nOriginal constraints:\n- ")
			ctxText.WriteString(strings.Join(run.OriginalConstraints, "\n- "))
		}
		if len(plan.Constraints) > 0 {
			ctxText.WriteString("\n\nPool constraints:\n- ")
			ctxText.WriteString(strings.Join(plan.Constraints, "\n- "))
		}
		if original := strings.TrimSpace(s.originalUserRequest()); original != "" {
			fmt.Fprintf(&ctxText, "\n\nOriginal user request:\n%s", clipText(original, 6000))
		}
		taskContext := ctxText.String()
		boardIDs := map[string]string{}
		for i := range plan.Tasks {
			t := &plan.Tasks[i]
			if t.BoardID != "" {
				boardIDs[t.ID] = t.BoardID
				continue
			}
			complexity := t.Complexity
			if complexity == 0 {
				complexity = 3
			}
			priority := t.Priority
			if priority == 0 {
				priority = 3
			}
			bt, err := s.tasks.Create(ctx, tracker.CreateInput{
				Title: t.Title, Description: t.Spec, Context: taskContext,
				Complexity: maxInt(complexity, 1), Priority: maxInt(priority, 1), Status: tracker.StatusBacklog,
				Component: "", Labels: nil, Epic: "",
				WriteScope: t.WriteScope, Acceptance: t.Acceptance,
				Kind: t.Kind, WorkerID: t.WorkerID, Verification: t.Verification,
				CreatedBy: "master", OriginSessionID: s.sessionID,
				RunID: runID, BatchID: runID, ReplacesTaskID: t.ReplacesTaskID,
			}, "master")
			if err != nil {
				return err
			}
			t.BoardID = bt.ID
			boardIDs[t.ID] = bt.ID
		}
		for i := range plan.Tasks {
			t := &plan.Tasks[i]
			var deps []string
			for _, dep := range t.DependsOn {
				if boardID := boardIDs[dep]; boardID != "" {
					deps = append(deps, boardID)
				}
			}
			if len(deps) > 0 && t.BoardID != "" {
				if err := s.tasks.SetDependencies(ctx, t.BoardID, deps, "master"); err != nil {
					return err
				}
			}
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return fmt.Errorf("run is not initialized")
	}
	if s.planSubmitted {
		return fmt.Errorf("a follow-up plan has already been submitted; wait for it to run")
	}
	switch s.run.Phase {
	case domain.RunPlanning, domain.RunApproval:
		if s.run.OriginalGoal == "" {
			s.run.OriginalGoal = plan.Goal
			s.run.OriginalAcceptance = append([]string(nil), plan.Acceptance...)
			s.run.OriginalConstraints = append([]string(nil), plan.Constraints...)
		}
		stored := clonePlan(plan)
		s.pendingPlan = &stored
		s.run.Plan = &stored
		s.run.Plans = append(s.run.Plans, clonePlan(stored))
		s.run.PoolGoal = plan.Goal
		s.run.Goal = s.run.OriginalGoal
		s.run.Phase = domain.RunApproval
	case domain.RunRunning, domain.RunReviewing:
		if s.run.MaxIterations > 0 && s.run.Iteration+1 >= s.run.MaxIterations {
			return fmt.Errorf("maximum iterations reached (%d); finish the current work", s.run.MaxIterations)
		}
		// Next pool: keep completed tasks, append new ones with pool-unique IDs.
		prefix := fmt.Sprintf("p%d-", s.run.Iteration+1)
		remap := map[string]string{}
		for i := range plan.Tasks {
			old := plan.Tasks[i].ID
			remap[old] = prefix + old
		}
		for i := range plan.Tasks {
			plan.Tasks[i].ID = remap[plan.Tasks[i].ID]
			for j := range plan.Tasks[i].DependsOn {
				if v, ok := remap[plan.Tasks[i].DependsOn[j]]; ok {
					plan.Tasks[i].DependsOn[j] = v
				}
			}
			plan.Tasks[i].Status = domain.TaskPending
		}
		normalizeTasks(plan.Tasks)
		s.run.Tasks = append(s.run.Tasks, plan.Tasks...)
		stored := clonePlan(plan)
		s.run.Plan = &stored
		s.run.Plans = append(s.run.Plans, clonePlan(stored))
		if s.run.OriginalGoal == "" {
			s.run.OriginalGoal = s.run.Goal
		}
		if s.run.Goal == "" {
			s.run.Goal = s.run.OriginalGoal
		}
		s.run.PoolGoal = plan.Goal
		s.run.Iteration++
		s.newPool = true
		s.planSubmitted = true
	default:
		return fmt.Errorf("cannot submit a plan in phase %s", s.run.Phase)
	}
	go s.save()
	s.publish("plan.ready", "", plan)
	s.stopTurn = true
	return nil
}

func clonePlan(plan domain.Plan) domain.Plan {
	b, _ := json.Marshal(plan)
	var out domain.Plan
	_ = json.Unmarshal(b, &out)
	return out
}

func preparePlanReplacements(run *domain.Run, plan *domain.Plan) error {
	if run == nil || plan == nil {
		return nil
	}
	oldByKey := map[string]domain.Task{}
	for _, t := range run.Tasks {
		for _, key := range []string{t.BoardID, t.ID} {
			if key != "" {
				oldByKey[key] = t
			}
		}
	}
	newIDs := map[string]bool{}
	for _, t := range plan.Tasks {
		newIDs[t.ID] = true
	}
	replaced := map[string]string{}
	for i := range plan.Tasks {
		t := &plan.Tasks[i]
		raw := strings.TrimSpace(t.ReplacesTaskID)
		if raw == "" {
			continue
		}
		if newIDs[raw] || raw == t.ID {
			return fmt.Errorf("task %q cannot replace a task from the same plan; replacements must target a failed task from an earlier pool", t.ID)
		}
		old, ok := oldByKey[raw]
		if !ok {
			return fmt.Errorf("task %q replaces unknown task %q", t.ID, raw)
		}
		if old.Status != domain.TaskFailed {
			return fmt.Errorf("task %q can replace only a failed task; %s is %s", t.ID, firstNonEmpty(old.BoardID, old.ID), old.Status)
		}
		target := firstNonEmpty(old.BoardID, old.ID)
		if prev, ok := replaced[target]; ok {
			return fmt.Errorf("tasks %q and %q both replace %s", prev, t.ID, target)
		}
		replaced[target] = t.ID
		t.ReplacesTaskID = target
	}
	return nil
}

func taskKey(t domain.Task) string {
	if t.BoardID != "" {
		return t.BoardID
	}
	return t.ID
}

func replacementSatisfied(tasks []domain.Task, key string) bool {
	seen := map[string]bool{}
	queue := []string{key}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		for _, t := range tasks {
			if t.ReplacesTaskID != current {
				continue
			}
			switch t.Status {
			case domain.TaskDone:
				return true
			case domain.TaskCanceled:
				queue = append(queue, taskKey(t))
			}
		}
	}
	return false
}

func (s *Service) canFinish() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil || len(s.run.Tasks) == 0 {
		return fmt.Errorf("cannot finish: create Board tasks and complete them first")
	}
	researchGoal := false
	goal := strings.ToLower(firstNonEmpty(s.run.OriginalGoal, s.run.Goal))
	for _, word := range []string{"research", "analy", "audit", "исслед", "изуч", "анализ", "аудит"} {
		if strings.Contains(goal, word) {
			researchGoal = true
			break
		}
	}
	researchDone, hasResearch := false, false
	for _, t := range s.run.Tasks {
		if t.Kind == "research" {
			hasResearch = true
			if t.Status == domain.TaskDone {
				researchDone = true
			}
		}
		switch t.Status {
		case domain.TaskDone:
			continue
		case domain.TaskCanceled:
			if strings.TrimSpace(t.CancelReason) == "" && !replacementSatisfied(s.run.Tasks, taskKey(t)) {
				return fmt.Errorf("cannot finish: task %s was cancelled without a replacement or explicit reason", t.ID)
			}
			continue
		case domain.TaskFailed:
			return fmt.Errorf("cannot finish: task %s failed; replace it with a follow-up plan or cancel the requirement with a reason", t.ID)
		case domain.TaskReview:
			return fmt.Errorf("cannot finish: task %s is still awaiting review; decide it first", t.ID)
		case domain.TaskBlocked:
			return fmt.Errorf("cannot finish: task %s is blocked; resolve its blockers first", t.ID)
		case domain.TaskNeedsPlanning:
			return fmt.Errorf("cannot finish: task %s needs planning; split it into child tasks or return it to Ready", t.ID)
		case domain.TaskPending, domain.TaskRunning, domain.TaskQueued:
			return fmt.Errorf("cannot finish: task %s is still %s; wait for it to finish", t.ID, t.Status)
		default:
			if strings.TrimSpace(t.Error) != "" {
				return fmt.Errorf("cannot finish: task %s has unknown state %q: %s", t.ID, t.Status, t.Error)
			}
			return fmt.Errorf("cannot finish: task %s has unknown state %q", t.ID, t.Status)
		}
	}
	if researchGoal && (!hasResearch || !researchDone) {
		return fmt.Errorf("research goal requires a completed research task assigned to the researcher profile; add or complete research tasks before finish_run")
	}
	return nil
}

func (s *Service) finish(summary string) {
	s.mu.Lock()
	s.finishFlag = true
	s.lastSummary = summary
	s.stopTurn = true
	s.mu.Unlock()
}

func (s *Service) validatePlan(plan *domain.Plan) error {
	ids := map[string]bool{}
	for i := range plan.Tasks {
		t := &plan.Tasks[i]
		if t.ID == "" {
			return fmt.Errorf("task %d has no id", i+1)
		}
		if ids[t.ID] {
			return fmt.Errorf("duplicate task id %q", t.ID)
		}
		ids[t.ID] = true
		w, err := s.workerStrict(t.WorkerID)
		if err != nil {
			w = s.defaultWorker(t.Kind)
			if w.ID == "" {
				return fmt.Errorf("no worker profiles configured")
			}
			t.WorkerID = w.ID
		}
		if t.Kind == "" {
			if strings.EqualFold(w.ID, "researcher") || strings.EqualFold(w.ID, "research") {
				t.Kind = "research"
			} else {
				t.Kind = "work"
			}
		}
		t.Model = w.Model
		t.Status = domain.TaskPending
	}
	for _, t := range plan.Tasks {
		for _, dep := range t.DependsOn {
			if !ids[dep] {
				return fmt.Errorf("task %q depends on unknown task %q", t.ID, dep)
			}
		}
	}
	if cycle := findCycle(plan.Tasks); cycle != "" {
		return fmt.Errorf("task dependency cycle: %s", cycle)
	}
	workers := map[string]config.WorkerConfig{}
	for _, w := range s.profile.Workers {
		workers[w.ID] = w
	}
	var verifierID string
	for _, w := range s.profile.Workers {
		id := strings.ToLower(w.ID)
		if id == "verifier" || id == "reviewer" {
			verifierID = w.ID
			break
		}
	}
	for i := range plan.Tasks {
		a := plan.Tasks[i]
		wa, ok := workers[a.WorkerID]
		if ok && wa.Access(s.cfg.Permissions) == config.Write && len(a.WriteScope) == 0 {
			return fmt.Errorf("task %q must define a non-empty write_scope for worker %s", a.ID, a.WorkerID)
		}
		for j := i + 1; j < len(plan.Tasks); j++ {
			b := plan.Tasks[j]
			wb, ok := workers[b.WorkerID]
			if !ok || wb.Access(s.cfg.Permissions) != config.Write {
				continue
			}
			if !scopesOverlap(a.WriteScope, b.WriteScope) {
				continue
			}
			if hasDependencyPath(plan.Tasks, a.ID, b.ID) || hasDependencyPath(plan.Tasks, b.ID, a.ID) {
				continue
			}
			return fmt.Errorf("tasks %q and %q touch the same package/directory (%s); add depends_on so they run in order or split their write_scope", a.ID, b.ID, scopeDir(a.WriteScope[0]))
		}
	}
	if verifierID != "" {
		var qa *domain.Task
		for i := range plan.Tasks {
			if plan.Tasks[i].WorkerID == verifierID {
				qa = &plan.Tasks[i]
				break
			}
		}
		if qa == nil {
			return fmt.Errorf("plan must include a final read-only QA task assigned to worker %q", verifierID)
		}
		if len(qa.WriteScope) > 0 {
			return fmt.Errorf("QA task %q is read-only and must have write_scope []", qa.ID)
		}
		for _, other := range plan.Tasks {
			if other.ID == qa.ID || other.WorkerID == verifierID {
				continue
			}
			if other.Kind == "research" {
				continue
			}
			if !hasDependencyPath(plan.Tasks, qa.ID, other.ID) {
				return fmt.Errorf("QA task %q must depend on %q", qa.ID, other.ID)
			}
		}
	}
	return nil
}

func normalizeScope(scope string) string {
	scope = strings.TrimSpace(filepath.ToSlash(scope))
	scope = strings.TrimPrefix(scope, "./")
	scope = strings.TrimSuffix(scope, "/")
	return scope
}

func scopeDir(scope string) string {
	scope = normalizeScope(scope)
	if scope == "" {
		return ""
	}
	if strings.ContainsAny(scope, "*?[") {
		return filepath.ToSlash(filepath.Dir(scope))
	}
	base := filepath.Base(scope)
	if strings.Contains(base, ".") {
		return filepath.ToSlash(filepath.Dir(scope))
	}
	return scope
}

func scopesOverlap(a, b []string) bool {
	for _, rawX := range a {
		x := scopeDir(rawX)
		if x == "" {
			continue
		}
		for _, rawY := range b {
			y := scopeDir(rawY)
			if y == "" {
				continue
			}
			if x == y || strings.HasPrefix(x, y+"/") || strings.HasPrefix(y, x+"/") {
				return true
			}
		}
	}
	return false
}

func hasDependencyPath(tasks []domain.Task, from, to string) bool {
	byID := map[string]domain.Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	seen := map[string]bool{}
	var visit func(string) bool
	visit = func(id string) bool {
		if id == to {
			return true
		}
		if seen[id] {
			return false
		}
		seen[id] = true
		for _, dep := range byID[id].DependsOn {
			if visit(dep) {
				return true
			}
		}
		return false
	}
	return visit(from)
}

func findCycle(tasks []domain.Task) string {
	state := map[string]int{}
	byID := map[string]domain.Task{}
	for _, t := range tasks {
		byID[t.ID] = t
	}
	var visit func(string, string) string
	visit = func(id, path string) string {
		if state[id] == 1 {
			return path + " -> " + id
		}
		if state[id] == 2 {
			return ""
		}
		state[id] = 1
		for _, dep := range byID[id].DependsOn {
			if c := visit(dep, path+" -> "+id); c != "" {
				return c
			}
		}
		state[id] = 2
		return ""
	}
	for _, t := range tasks {
		if c := visit(t.ID, ""); c != "" {
			return c
		}
	}
	return ""
}

func (s *Service) watchBatch(ctx context.Context, seq uint64) {
	var waitingUserStart time.Time
	var waitingUserRun string
	earlyReviewed := map[string]struct{}{}
	defer func() {
		if !waitingUserStart.IsZero() {
			s.recordInterval(waitingUserRun, "waiting_user", "questions", "", waitingUserStart, time.Now())
		}
		s.mu.Lock()
		if s.watchSeq == seq {
			s.watching = false
			s.running = false
			s.cancel = nil
		}
		s.mu.Unlock()
	}()
	if s.tasks == nil {
		s.fail("task tracker unavailable")
		return
	}
	for {
		if ctx.Err() != nil {
			return
		}
		s.mu.Lock()
		runID := s.run.ID
		iteration := s.run.Iteration
		maxIter := s.run.MaxIterations
		s.mu.Unlock()
		tasks, err := s.tasks.ByBatch(ctx, runID)
		if err != nil {
			s.fail("read batch: " + err.Error())
			return
		}
		s.includeBatchTasks(tasks)
		s.syncRunFromBoard(tasks)
		state := s.Reconcile(ctx)
		if state.Code == "questions" {
			if waitingUserStart.IsZero() {
				waitingUserStart, waitingUserRun = time.Now(), runID
			}
		} else if !waitingUserStart.IsZero() {
			s.recordInterval(waitingUserRun, "waiting_user", "questions", "", waitingUserStart, time.Now())
			waitingUserStart = time.Time{}
		}
		switch state.Code {
		case "questions":
			if !sleepCtx(ctx, time.Second) {
				return
			}
			continue
		case "needs_planning":
			if len(state.NeedsPlanning) > 0 {
				s.pauseForPlanning(state.NeedsPlanning[0])
			} else {
				s.pauseRun(state.Reason)
			}
			return
		case "missing_model", "no_worker":
			s.pauseRun(state.Reason)
			return
		case "approval", "paused":
			return
		}
		if state.Action == "start" {
			if err := s.ensureQueue(ctx); err != nil {
				s.fail("cannot start queue: " + err.Error())
				return
			}
			if !sleepCtx(ctx, 300*time.Millisecond) {
				return
			}
			continue
		}
		if state.Action == "stop" {
			switch state.Phase {
			case domain.RunFailed, domain.RunCancelled, domain.RunCompleted:
				return
			}
			if state.Code == "failed_tasks" || state.Code == "blocked" || state.Code == "no_run" {
				s.fail(state.Reason)
				return
			}
		}
		terminal := len(tasks) > 0
		reviewReady := false
		for _, t := range tasks {
			switch t.Status {
			case tracker.StatusReady, tracker.StatusClaimed, tracker.StatusInProgress:
				terminal = false
			case tracker.StatusReview:
				if _, tried := earlyReviewed[t.ID+"\x00"+t.Commit]; !tried {
					reviewReady = true
				}
			}
		}
		if !terminal {
			if reviewReady {
				s.beginEarlyReview()
				reviewErr := s.reviewWithMasterMode(ctx, true)
				if reviewErr == nil {
					if _, _, mergeErr := s.mergeApprovedTasks(ctx); mergeErr != nil {
						reviewErr = fmt.Errorf("merge approved branch: %w", mergeErr)
					} else if baseErr := s.setPendingTaskBases(ctx); baseErr != nil {
						reviewErr = fmt.Errorf("update dependent task bases: %w", baseErr)
					}
				}
				s.endEarlyReview()
				if reviewErr != nil {
					if ctx.Err() != nil {
						return
					}
					if s.pauseQueue != nil {
						s.pauseQueue()
					}
					s.fail("early branch review: " + reviewErr.Error())
					return
				}
				for _, t := range tasks {
					if t.Status == tracker.StatusReview {
						earlyReviewed[t.ID+"\x00"+t.Commit] = struct{}{}
					}
				}
				tasks, err = s.tasks.ByBatch(ctx, runID)
				if err != nil {
					s.fail("read batch: " + err.Error())
					return
				}
				s.includeBatchTasks(tasks)
				s.syncRunFromBoard(tasks)
				continue
			}
			if !sleepCtx(ctx, time.Second) {
				return
			}
			continue
		}

		// Pause the queue during review so newly unblocked dependents and
		// follow-up tasks cannot start before approved branches are integrated.
		if s.pauseQueue != nil {
			s.pauseQueue()
		}
		if err := s.reviewWithMaster(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.fail("master review: " + err.Error())
			return
		}
		_, conflictFix, err := s.mergeApprovedTasks(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			s.fail("merge approved tasks: " + err.Error())
			return
		}
		s.mu.Lock()
		finish := s.finishFlag
		newPool := s.newPool
		summary := s.lastSummary
		s.finishFlag = false
		s.newPool = false
		s.planSubmitted = false
		s.mu.Unlock()
		if conflictFix {
			// A conflict fix task must run and be reviewed before finishing.
			finish = false
		}
		if finish {
			if err := s.verifyIntegration(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.fail("integration verification failed: " + err.Error())
				return
			}
			if err := s.completeBatch(summary); err != nil {
				s.fail("cannot complete run: " + err.Error())
				return
			}
			return
		}

		tasks, err = s.tasks.ByBatch(ctx, runID)
		if err != nil {
			s.fail("read batch: " + err.Error())
			return
		}
		s.syncRunFromBoard(tasks)

		if newPool {
			if iteration+1 >= maxIter {
				s.mu.Lock()
				s.run.Phase = domain.RunPaused
				s.run.Error = fmt.Sprintf("maximum iterations reached (%d)", maxIter)
				s.running = false
				s.mu.Unlock()
				s.save()
				return
			}
			s.cancelSupersededFailedTasks(context.Background())
			s.mu.Lock()
			s.run.Phase = domain.RunRunning
			ids := make([]string, 0, len(s.run.Tasks))
			for _, t := range s.run.Tasks {
				if t.BoardID != "" && (t.Status == domain.TaskPending || t.Status == domain.TaskBlocked) {
					ids = append(ids, t.BoardID)
				}
			}
			s.mu.Unlock()
			if err := s.setPendingTaskBases(ctx); err != nil {
				s.fail("set task base: " + err.Error())
				return
			}
			_ = s.tasks.AssignBatch(context.Background(), ids, runID)
			if err := s.ensureQueue(context.Background()); err != nil {
				s.fail("cannot start queue: " + err.Error())
				return
			}
			continue
		}

		runnable, reviewLeft, blockedLeft, failedLeft := false, false, false, false
		for _, bt := range tasks {
			switch bt.Status {
			case tracker.StatusReady, tracker.StatusClaimed, tracker.StatusInProgress:
				runnable = true
			case tracker.StatusReview:
				reviewLeft = true
			case tracker.StatusBlocked:
				blockedLeft = true
			case tracker.StatusBacklog:
				if bt.FailureReason != "" {
					failedLeft = true
				}
			}
		}
		if runnable {
			if err := s.setPendingTaskBases(ctx); err != nil {
				s.fail("set task base: " + err.Error())
				return
			}
			s.mu.Lock()
			s.run.Phase = domain.RunRunning
			s.mu.Unlock()
			s.save()
			s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunRunning, "run_id": runID})
			if err := s.ensureQueue(context.Background()); err != nil {
				s.fail("cannot start queue: " + err.Error())
				return
			}
			continue
		}
		if reviewLeft {
			s.fail("master review ended without deciding every review task")
			return
		}
		if blockedLeft || failedLeft {
			s.fail("run is blocked by unfinished or failed tasks")
			return
		}
		if err := s.canFinish(); err == nil {
			// All work is approved; tolerate a model that omitted finish_run.
			if err := s.verifyIntegration(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.fail("integration verification failed: " + err.Error())
				return
			}
			if err := s.completeBatch(lastAssistant(s.Messages())); err != nil {
				s.fail("cannot complete run: " + err.Error())
				return
			}
			return
		} else {
			s.fail("master review ended without finish_run or follow-up plan: " + err.Error())
			return
		}
	}
}

func (s *Service) pauseForPlanning(boardID string) {
	if s.pauseQueue != nil {
		s.pauseQueue()
	}
	s.mu.Lock()
	message := fmt.Sprintf("task %s needs planning: split it into child tasks or return it to Ready, then Resume the run", boardID)
	s.run.Phase = domain.RunPaused
	s.run.Error = message
	s.running = false
	if s.pausedSince.IsZero() {
		s.pausedSince, s.pausedReason = time.Now(), "needs_planning"
	}
	s.mu.Unlock()
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunPaused, "error": message, "awaiting": "needs_planning", "task_id": boardID})
}

func sleepCtx(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (s *Service) includeBatchTasks(tasks []tracker.Task) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return
	}
	known := map[string]bool{}
	for _, t := range s.run.Tasks {
		if t.BoardID != "" {
			known[t.BoardID] = true
		}
	}
	for _, bt := range tasks {
		if known[bt.ID] {
			continue
		}
		s.run.Tasks = append(s.run.Tasks, domain.Task{
			ID: bt.ID, BoardID: bt.ID, Title: bt.Title, Spec: bt.Description,
			Complexity: bt.Complexity, Priority: bt.Priority, Kind: bt.Kind,
			WorkerID: bt.WorkerID, Status: domain.TaskPending, ReplacesTaskID: bt.ReplacesTaskID,
		})
	}
}

func (s *Service) syncRunFromBoard(tasks []tracker.Task) {
	byBoard := map[string]tracker.Task{}
	for _, t := range tasks {
		byBoard[t.ID] = t
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return
	}
	for i := range s.run.Tasks {
		bt, ok := byBoard[s.run.Tasks[i].BoardID]
		if !ok {
			continue
		}
		s.run.Tasks[i].Branch = bt.Branch
		s.run.Tasks[i].BaseCommit = bt.BaseCommit
		s.run.Tasks[i].Commit = bt.Commit
		s.run.Tasks[i].VerifyStatus = bt.VerifyStatus
		s.run.Tasks[i].VerifyOutput = bt.VerifyOutput
		if len(bt.Verification) > 0 {
			s.run.Tasks[i].Verification = append([]string(nil), bt.Verification...)
		}
		s.run.Tasks[i].ReplacesTaskID = bt.ReplacesTaskID
		s.run.Tasks[i].CancelReason = bt.CancelReason
		switch bt.Status {
		case tracker.StatusDone:
			s.run.Tasks[i].Status = domain.TaskDone
			s.run.Tasks[i].Error = ""
		case tracker.StatusReview:
			s.run.Tasks[i].Status = domain.TaskReview
		case tracker.StatusBlocked:
			s.run.Tasks[i].Status = domain.TaskBlocked
		case tracker.StatusNeedsPlanning:
			s.run.Tasks[i].Status = domain.TaskNeedsPlanning
		case tracker.StatusReady:
			s.run.Tasks[i].Status = domain.TaskPending
		case tracker.StatusClaimed, tracker.StatusInProgress:
			s.run.Tasks[i].Status = domain.TaskRunning
		case tracker.StatusBacklog:
			if bt.FailureReason != "" {
				s.run.Tasks[i].Status = domain.TaskFailed
				s.run.Tasks[i].Error = bt.FailureReason
			} else {
				s.run.Tasks[i].Status = domain.TaskPending
			}
		case tracker.StatusCancelled:
			s.run.Tasks[i].Status = domain.TaskCanceled
		default:
			s.run.Tasks[i].Status = domain.TaskStatus("unknown")
			s.run.Tasks[i].Error = "unknown board status: " + string(bt.Status)
		}
	}
}

func (s *Service) verifyIntegration(ctx context.Context) error {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	if run == nil || run.IntegrationDir == "" {
		return nil
	}
	if !pathx.IsAbs(run.IntegrationDir) || s.cwd == "" || !pathx.Within(s.cwd, run.IntegrationDir) {
		return fmt.Errorf("integration worktree %q is outside the current workspace %q", run.IntegrationDir, s.cwd)
	}
	started := time.Now()
	res := verify.Run(ctx, s.cfg, run.IntegrationDir)
	if s.usage != nil {
		ended := time.Now()
		_ = s.usage.AddSpan(ctx, domain.MetricSpan{
			Kind: "interval", Name: "verify", RunID: run.ID, SessionID: s.sessionID,
			StartedAt: started, EndedAt: ended, DurationMS: ended.Sub(started).Milliseconds(), Outcome: res.Status,
		})
	}
	text := verify.Format(res, 12000)
	evidence := verificationEvidence(res)
	integrationSHA, _ := (gitx.Repo{Dir: run.IntegrationDir}).Head(ctx)
	targetSHA, _ := targetBranchHead(ctx, gitx.Repo{Dir: s.cwd}, run)
	now := time.Now()
	s.mu.Lock()
	if s.run != nil {
		s.run.IntegrationVerifyStatus = res.Status
		s.run.IntegrationVerifyOutput = text
		s.run.IntegrationVerification = evidence
		s.run.IntegrationVerifiedSHA = integrationSHA
		s.run.IntegrationVerifiedTargetSHA = targetSHA
		s.run.VerifiedAt = &now
	}
	s.mu.Unlock()
	s.save()
	s.publish("integration.verification", text, map[string]any{"status": res.Status})
	if !res.OK() {
		return fmt.Errorf("%s", clipText(text, 2500))
	}
	return nil
}

func targetBranchHead(ctx context.Context, repo gitx.Repo, run *domain.Run) (string, error) {
	if run != nil && run.TargetBranch != "" {
		return repo.BranchHead(ctx, run.TargetBranch)
	}
	return repo.Head(ctx)
}

func (s *Service) setPendingTaskBases(ctx context.Context) error {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	if run == nil || run.IntegrationDir == "" || s.tasks == nil {
		return nil
	}
	head, err := (gitx.Repo{Dir: run.IntegrationDir}).Head(ctx)
	if err != nil {
		return err
	}
	for _, t := range run.Tasks {
		if t.BoardID == "" {
			continue
		}
		bt, err := s.tasks.Get(ctx, t.BoardID)
		if err != nil {
			continue
		}
		switch bt.Status {
		case tracker.StatusReady, tracker.StatusBlocked, tracker.StatusBacklog:
			if err := s.tasks.SetBaseCommit(ctx, t.BoardID, head); err != nil {
				return err
			}
			if err := s.augmentTaskContext(ctx, run.IntegrationDir, bt); err != nil {
				return err
			}
		}
	}
	return nil
}

// augmentTaskContext appends compact results of completed dependencies so the
// worker can reuse their API and files without rediscovering them.
func (s *Service) augmentTaskContext(ctx context.Context, integrationDir string, bt *tracker.Task) error {
	if bt == nil || len(bt.DependsOn) == 0 {
		return nil
	}
	contextText := bt.Context
	added := false
	for _, depID := range bt.DependsOn {
		dep, err := s.tasks.Get(ctx, depID)
		if err != nil || dep.Status != tracker.StatusDone || dep.Commit == "" {
			continue
		}
		marker := fmt.Sprintf("[dependency %s commit %s]", dep.ID, short(dep.Commit, 8))
		if strings.Contains(contextText, marker) {
			continue
		}
		if !added {
			if strings.TrimSpace(contextText) != "" {
				contextText = strings.TrimRight(contextText, "\n") + "\n\nCompleted dependency results:\n"
			} else {
				contextText = "Completed dependency results:\n"
			}
			added = true
		}
		var b strings.Builder
		fmt.Fprintf(&b, "%s\n", marker)
		fmt.Fprintf(&b, "Title: %s\n", dep.Title)
		if dep.VerifyStatus != "" {
			fmt.Fprintf(&b, "Verification: %s\n", dep.VerifyStatus)
		}
		if results, err := s.tasks.Results(ctx, dep.ID); err == nil && len(results) > 0 {
			fmt.Fprintf(&b, "Summary: %s\n", clipText(results[0].Content, 1200))
		}
		if integrationDir != "" {
			if files, err := (gitx.Repo{Dir: integrationDir}).ShowFiles(ctx, dep.Commit); err == nil && len(files) > 0 {
				fmt.Fprintf(&b, "Changed files: %s\n", strings.Join(files, ", "))
			}
		}
		contextText += b.String()
	}
	if !added {
		return nil
	}
	return s.tasks.SetContext(ctx, bt.ID, contextText)
}

// cancelSupersededFailedTasks marks failed tasks cancelled when the master
// submits a follow-up plan to replace them, so the replacement can finish.
func (s *Service) cancelSupersededFailedTasks(ctx context.Context) {
	s.mu.Lock()
	tasks := append([]domain.Task(nil), s.run.Tasks...)
	s.mu.Unlock()
	if s.tasks == nil {
		return
	}
	replacements := map[string]domain.Task{}
	for _, t := range tasks {
		if t.ReplacesTaskID != "" && t.Status != domain.TaskFailed && t.Status != domain.TaskCanceled {
			replacements[t.ReplacesTaskID] = t
		}
	}
	for _, t := range tasks {
		if t.BoardID == "" || t.Status != domain.TaskFailed {
			continue
		}
		replacement, ok := replacements[t.BoardID]
		if !ok {
			continue
		}
		reason := "superseded by " + taskKey(replacement)
		bt, err := s.tasks.Get(ctx, t.BoardID)
		if err != nil {
			continue
		}
		switch bt.Status {
		case tracker.StatusBacklog, tracker.StatusBlocked, tracker.StatusReady:
			if _, err := s.tasks.TransitionAt(ctx, t.BoardID, bt.Revision, tracker.StatusCancelled, "conclave", reason); err == nil {
				s.mu.Lock()
				for i := range s.run.Tasks {
					if s.run.Tasks[i].BoardID == t.BoardID {
						s.run.Tasks[i].Status = domain.TaskCanceled
						s.run.Tasks[i].CancelReason = reason
					}
				}
				s.mu.Unlock()
			}
		}
	}
}

func (s *Service) completeBatch(summary string) error {
	if err := s.canFinish(); err != nil {
		return err
	}
	s.mu.Lock()
	s.run.Phase = domain.RunCompleted
	s.running = false
	s.cancel = nil
	s.mu.Unlock()
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunCompleted, "summary": summary})
	return nil
}

func (s *Service) execute(ctx context.Context) {
	defer func() {
		s.mu.Lock()
		s.running = false
		s.mu.Unlock()
	}()
	repo := gitx.Repo{Dir: s.cwd}
	if !repo.IsRepo(ctx) {
		s.fail("Conclave requires a git repository")
		return
	}
	if err := s.prepareWorkspace(ctx, repo); err != nil {
		s.fail("prepare workspace: " + err.Error())
		return
	}
	for {
		s.mu.Lock()
		iteration := s.run.Iteration
		maxIter := s.run.MaxIterations
		s.mu.Unlock()
		if iteration >= maxIter {
			s.mu.Lock()
			s.run.Phase = domain.RunPaused
			s.run.Error = fmt.Sprintf("maximum iterations reached (%d)", maxIter)
			s.mu.Unlock()
			s.save()
			s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunPaused})
			return
		}
		if err := s.executePool(ctx, repo); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.fail(err.Error())
			return
		}
		if ctx.Err() != nil {
			return
		}
		if err := s.reviewWithMaster(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			s.fail("master review: " + err.Error())
			return
		}
		s.mu.Lock()
		finish := s.finishFlag
		newPool := s.newPool
		summary := s.lastSummary
		s.finishFlag = false
		s.newPool = false
		s.planSubmitted = false
		s.mu.Unlock()
		if finish {
			if err := s.verifyIntegration(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.fail("integration verification failed: " + err.Error())
				return
			}
			if err := s.completeBatch(summary); err != nil {
				s.fail("cannot complete run: " + err.Error())
				return
			}
			return
		}
		if !newPool {
			if err := s.verifyIntegration(ctx); err != nil {
				if ctx.Err() != nil {
					return
				}
				s.fail("integration verification failed: " + err.Error())
				return
			}
			if err := s.completeBatch(lastAssistant(s.Messages())); err != nil {
				s.fail("cannot complete run: " + err.Error())
				return
			}
			return
		}
		s.mu.Lock()
		s.run.Phase = domain.RunRunning
		s.mu.Unlock()
		s.save()
	}
}

func (s *Service) prepareWorkspace(ctx context.Context, repo gitx.Repo) error {
	s.mu.Lock()
	if s.run.IntegrationBranch != "" {
		s.mu.Unlock()
		return nil
	}
	run := cloneRun(s.run)
	s.mu.Unlock()
	runsDir := filepath.Join(s.cwd, ".conclave", "runs")
	if err := os.MkdirAll(runsDir, 0o755); err == nil {
		_ = os.WriteFile(filepath.Join(runsDir, ".gitignore"), []byte("*\n"), 0o644)
	}
	targetBranch, _ := repo.CurrentBranch(ctx)
	if targetBranch == "HEAD" {
		targetBranch = ""
	}
	targetBase, _ := repo.Head(ctx)
	base, err := repo.Snapshot(ctx)
	if err != nil {
		return err
	}
	short := strings.ReplaceAll(run.ID, "run_", "")
	if len(short) > 12 {
		short = short[:12]
	}
	runDir := filepath.Join(s.cwd, ".conclave", "runs", short)
	integrationDir := filepath.Join(runDir, "integration")
	branch := "conclave/run-" + short + "/integration"
	if err := repo.WorktreeAdd(ctx, integrationDir, branch, base); err != nil {
		return err
	}
	s.mu.Lock()
	s.run.BaseRef = base
	s.run.TargetBranch = targetBranch
	s.run.TargetBaseSHA = targetBase
	s.run.RunDir = runDir
	s.run.IntegrationDir = integrationDir
	s.run.IntegrationBranch = branch
	s.mu.Unlock()
	s.save()
	return nil
}

func (s *Service) executePool(ctx context.Context, repo gitx.Repo) error {
	adm := newAdmission(s.profile, s.cfg)
	s.mu.Lock()
	s.run.Phase = domain.RunRunning
	s.mu.Unlock()
	s.save()

	type outcome struct {
		index int
		task  domain.Task
		usage domain.Usage
		err   error
	}
	results := make(chan outcome, 64)
	inFlight := map[int]bool{}
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		dispatched := false
		s.mu.Lock()
		// Fail tasks whose dependencies failed.
		for i := range s.run.Tasks {
			t := &s.run.Tasks[i]
			if t.Status != domain.TaskPending && t.Status != domain.TaskBlocked {
				continue
			}
			blocked := false
			failed := false
			for _, dep := range t.DependsOn {
				d := findTask(s.run.Tasks, dep)
				if d == nil {
					failed = true
					break
				}
				if d.Status == domain.TaskFailed || d.Status == domain.TaskCanceled {
					failed = true
				}
				if d.Status != domain.TaskDone {
					blocked = true
				}
			}
			switch {
			case failed:
				t.Status = domain.TaskFailed
				t.Error = "a dependency failed"
			case blocked:
				t.Status = domain.TaskBlocked
			default:
				t.Status = domain.TaskQueued
			}
		}
		// Dispatch ready queued tasks.
		for i := range s.run.Tasks {
			t := &s.run.Tasks[i]
			if t.Status != domain.TaskQueued || inFlight[i] {
				continue
			}
			if t.AttemptID == "" {
				t.AttemptID = domain.NewID("att")
			}
			w, err := s.worker(t.WorkerID)
			if err != nil {
				t.Status = domain.TaskFailed
				t.Error = err.Error()
				continue
			}
			_, model, err := s.client(w.Model)
			if err != nil {
				t.Status = domain.TaskFailed
				t.Error = err.Error()
				continue
			}
			if !adm.tryAcquire(model.Provider, w.ID) {
				continue
			}
			t.Status = domain.TaskRunning
			t.Attempts++
			now := time.Now()
			t.StartedAt = &now
			t.LastAgentID = domain.NewID("worker")
			task := *t
			if s.tasks != nil && t.BoardID != "" {
				_ = s.tasks.StartTask(ctx, t.BoardID, w.ID)
			}
			agentID := t.LastAgentID
			inFlight[i] = true
			dispatched = true
			s.publish("task.started", "", map[string]any{"task": task, "agent_id": agentID})
			provider := model.Provider
			go func(idx int, task domain.Task, w config.WorkerConfig, agentID string) {
				out := s.runTask(ctx, repo, task, w, agentID)
				out.index = idx
				adm.release(provider, w.ID)
				results <- out
			}(i, task, w, agentID)
		}
		pending := 0
		for _, t := range s.run.Tasks {
			if t.Status == domain.TaskPending || t.Status == domain.TaskBlocked || t.Status == domain.TaskQueued || t.Status == domain.TaskRunning {
				pending++
			}
		}
		s.mu.Unlock()
		if pending == 0 && len(inFlight) == 0 {
			return nil
		}
		if pending == 0 && !dispatched && len(inFlight) == 0 {
			return nil
		}
		if dispatched && len(inFlight) > 0 {
			// Still wait for at least one result; otherwise the loop would spin.
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case out := <-results:
			delete(inFlight, out.index)
			s.applyOutcome(ctx, repo, out)
		case <-time.After(200 * time.Millisecond):
		}
	}
}

func (s *Service) runTask(ctx context.Context, repo gitx.Repo, task domain.Task, w config.WorkerConfig, agentID string) (out struct {
	index int
	task  domain.Task
	usage domain.Usage
	err   error
}) {
	out.task = task
	attemptStart := time.Now()
	runID := ""
	modelRef := w.Model
	effort := w.Effort
	if effort == "" {
		effort = "medium"
	}
	defer func() {
		if s.usage == nil {
			return
		}
		ended := time.Now()
		status := string(out.task.Status)
		if status == "" {
			status = "failed"
		}
		reason := ""
		if out.err != nil {
			reason = coarseRetryReason(out.err)
		}
		_ = s.usage.AddSpan(context.Background(), domain.MetricSpan{
			Kind: "attempt", Name: "worker", SessionID: s.sessionID, RunID: runID, Pool: "pool",
			TaskID: firstNonEmpty(task.BoardID, task.ID), AttemptID: task.AttemptID, AgentID: agentID,
			Model: modelRef, Worker: w.ID, Effort: effort, Profile: s.profileLabel(), ProfileVersion: config.ProfileVersion(s.profile),
			StartedAt: attemptStart, EndedAt: ended, DurationMS: ended.Sub(attemptStart).Milliseconds(),
			Outcome: status, Reason: reason, ErrorCount: boolInt(out.err != nil),
		})
	}()
	client, model, err := s.client(w.Model)
	if err == nil && model.Ref != "" {
		modelRef = model.Ref
	}
	if err != nil {
		out.err = err
		out.task.Status = domain.TaskFailed
		return
	}
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	runID = run.ID
	if err := validateRunWorkspacePaths(run, s.cwd); err != nil {
		out.err = err
		out.task.Status = domain.TaskFailed
		out.task.Error = err.Error()
		return
	}
	short := strings.ReplaceAll(run.ID, "run_", "")
	if len(short) > 12 {
		short = short[:12]
	}
	taskBranch := fmt.Sprintf("%s/tasks/%s-a%d", strings.TrimSuffix(run.IntegrationBranch, "/integration"), sanitize(task.ID), task.Attempts)
	taskDir := filepath.Join(run.RunDir, "tasks", sanitize(task.ID)+fmt.Sprintf("-a%d", task.Attempts))
	base, err := (gitx.Repo{Dir: run.IntegrationDir}).Head(ctx)
	if err != nil {
		out.err = err
		out.task.Status = domain.TaskFailed
		return
	}
	if err := repo.WorktreeAdd(ctx, taskDir, taskBranch, base); err != nil {
		out.err = err
		out.task.Status = domain.TaskFailed
		return
	}
	out.task.Branch = taskBranch
	out.task.Worktree = taskDir
	s.mu.Lock()
	for i := range s.run.Tasks {
		if s.run.Tasks[i].ID == task.ID {
			s.run.Tasks[i].Branch = taskBranch
			s.run.Tasks[i].Worktree = taskDir
		}
	}
	s.mu.Unlock()
	s.save()

	reg := tools.WorkerRegistry(s.cfg, w, taskDir)
	readOnly := w.Access(s.cfg.Permissions) != config.Write
	if s.mcp != nil && !readOnly {
		s.mcp.AddTo(reg)
	}
	if s.jobs != nil && !readOnly && s.cfg.Permissions.Shell != "deny" {
		s.jobs.AddTo(reg)
	}
	if s.tasks != nil {
		reg.Add(listTasksTool{tr: s.tasks})
		if !readOnly {
			reg.Add(suggestTaskTool{tr: s.tasks})
			reg.Add(commentTaskTool{tr: s.tasks})
		}
	}
	reg.Add(listWorkersTool{profile: s.profile})
	if s.questions != nil && !readOnly {
		reg.Add(questions.AskTool{Svc: s.questions, Autonomous: true})
	}
	system := prompt.WorkerSystem(s.cfg, task, w, taskDir)
	rt := agent.New(agent.Config{
		AgentID: agentID, SessionID: s.sessionID, RunID: run.ID, AttemptID: task.AttemptID,
		Pool: fmt.Sprintf("pool-%d", run.Iteration+1), TaskID: firstNonEmpty(task.BoardID, task.ID),
		ProfileName: s.profileLabel(), ProfileVersion: config.ProfileVersion(s.profile),
		Model: model, Client: client, System: system, Effort: effort, MaxSteps: w.MaxSteps,
		Cwd: taskDir, Mode: domain.ModeBuild, Tools: reg, Events: s.bus,
		Permissions: tools.Env{Cwd: taskDir, Mode: domain.ModeBuild, Permissions: s.cfg.Permissions, WriteScope: task.WriteScope, ReadOnly: readOnly},
	})
	res, err := rt.Run(ctx, []domain.Message{{
		ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
		Content: "Execute the assigned task now. Inspect the worktree, implement the change, verify it, and leave the result committed.",
	}})
	out.usage = res.Usage
	out.task.Usage.Add(res.Usage)
	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if discarded, cerr := (gitx.Repo{Dir: taskDir}).DiscardOutsideScopes(cleanCtx, base, task.WriteScope, readOnly); cerr == nil && len(discarded) > 0 {
		s.publish("task.cleanup", "discarded changes outside write_scope: "+strings.Join(discarded, ", "), map[string]any{"task_id": task.ID})
	}
	cleanCancel()
	s.mu.Lock()
	for _, rec := range res.Records {
		s.run.Ledger.Add(rec)
		s.recordUsage(rec, rec.AgentID)
	}
	s.recordSpans(res.Spans)
	s.mu.Unlock()
	if err != nil {
		out.err = err
		out.task.Status = domain.TaskFailed
		out.task.Error = err.Error()
		out.task.Summary = lastAssistant(res.Messages)
		return
	}
	out.task.Summary = lastAssistant(res.Messages)
	var commit string
	wtRepo := gitx.Repo{Dir: taskDir}
	if readOnly {
		commit, err = wtRepo.Head(ctx)
	} else {
		commit, err = wtRepo.CommitScoped(ctx, "conclave: "+task.ID+" "+task.Title, task.WriteScope)
	}
	if err != nil {
		out.err = err
		out.task.Status = domain.TaskFailed
		out.task.Error = err.Error()
		return
	}
	out.task.Commit = commit
	if diff, derr := (gitx.Repo{Dir: taskDir}).Diff(ctx, base); derr == nil {
		out.task.Diff = clipText(diff, 40000)
	}
	out.task.Status = domain.TaskDone
	return
}

func (s *Service) applyOutcome(ctx context.Context, repo gitx.Repo, out struct {
	index int
	task  domain.Task
	usage domain.Usage
	err   error
}) {
	s.mu.Lock()
	var runCopy *domain.Run
	if s.run != nil {
		runCopy = cloneRun(s.run)
	}
	if out.index >= 0 && out.index < len(s.run.Tasks) {
		t := &s.run.Tasks[out.index]
		t.Usage = out.task.Usage
		t.Commit = out.task.Commit
		t.Summary = out.task.Summary
		t.Diff = out.task.Diff
		t.Error = out.task.Error
		if out.err != nil {
			t.Status = domain.TaskFailed
			if t.Error == "" {
				t.Error = out.err.Error()
			}
			if s.tasks != nil && t.BoardID != "" {
				_, _ = s.tasks.Transition(ctx, t.BoardID, tracker.StatusBlocked, "conclave")
			}
		} else {
			t.Status = domain.TaskReview
			if s.tasks != nil && t.BoardID != "" {
				_, _ = s.tasks.Transition(ctx, t.BoardID, tracker.StatusReview, "conclave")
			}
		}
		now := time.Now()
		t.FinishedAt = &now
	}
	s.mu.Unlock()

	if out.err == nil && runCopy != nil && out.task.Commit != "" {
		integration := gitx.Repo{Dir: runCopy.IntegrationDir}
		if err := integration.Merge(ctx, out.task.Branch, "conclave: merge "+out.task.ID+" "+out.task.Title); err != nil {
			s.mu.Lock()
			if out.index < len(s.run.Tasks) {
				t := &s.run.Tasks[out.index]
				t.Status = domain.TaskFailed
				t.Error = "merge conflict: " + err.Error()
				if s.tasks != nil && t.BoardID != "" {
					_, _ = s.tasks.Transition(ctx, t.BoardID, tracker.StatusBlocked, "conclave")
				}
			}
			s.mu.Unlock()
			s.publish("merge.conflict", err.Error(), map[string]any{"task_id": out.task.ID})
		} else {
			s.mu.Lock()
			if out.index < len(s.run.Tasks) {
				s.run.Tasks[out.index].Status = domain.TaskDone
			}
			s.mu.Unlock()
			s.publish("merge.completed", "", map[string]any{"task_id": out.task.ID})
		}
	}
	s.mu.Lock()
	if s.run != nil {
		s.run.Usage.Add(out.usage)
	}
	s.mu.Unlock()
	s.save()
	s.publish("task.finished", "", map[string]any{"task": out.task, "error": errorString(out.err)})
}

func (s *Service) reviewWithMaster(ctx context.Context) error {
	return s.reviewWithMasterMode(ctx, false)
}

// reviewWithMasterMode decides review tasks. In early mode it reviews completed
// independent branches while unrelated workers keep running: phase stays
// running, follow-up planning is disabled, and the queue holds only the brief
// decision/merge window so dependents cannot start from a stale base.
func (s *Service) reviewWithMasterMode(ctx context.Context, early bool) (err error) {
	s.mu.Lock()
	runID := s.run.ID
	masterRef := s.MasterModel()
	if !early {
		s.run.Phase = domain.RunReviewing
	}
	s.mu.Unlock()
	reviewedAt := time.Now()
	reviewReason := ""
	if early {
		reviewReason = "early_branch"
	}
	defer func() {
		if s.usage == nil {
			return
		}
		ended := time.Now()
		outcome := "ok"
		if err != nil {
			outcome = "error"
		}
		_ = s.usage.AddSpan(context.Background(), domain.MetricSpan{
			Kind: "interval", Name: "review", RunID: runID, SessionID: s.sessionID,
			StartedAt: reviewedAt, EndedAt: ended, DurationMS: ended.Sub(reviewedAt).Milliseconds(),
			Outcome: outcome, Reason: reviewReason,
		})
	}()
	if !early {
		s.save()
		s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunReviewing, "run_id": runID})
	}

	client, model, err := s.client(masterRef)
	if err != nil {
		return err
	}
	// Review is intentionally tool-light: the master must make decisions from
	// the result versions and suggestions instead of inspecting every worktree.
	reg := tools.NewRegistry()
	if !early {
		reg.Add(submitPlanTool{svc: s})
		reg.Add(finishRunTool{svc: s})
	}
	if s.tasks != nil {
		reg.Add(listTasksTool{tr: s.tasks})
		reg.Add(commentTaskTool{tr: s.tasks})
		reg.Add(reviewResultsTool{svc: s})
	}
	reg.Add(listWorkersTool{profile: s.profile})
	if s.questions != nil {
		reg.Add(questions.AskTool{Svc: s.questions})
	}
	effort := s.profile.Master.Effort
	if effort == "" {
		effort = "high"
	}
	reviewInstructions := "\n\nReview instructions:\n" +
		"- Call review_results ONCE with a decision for EVERY and ONLY task whose status is review. Use exact board_id values " +
		"(for example TEAMRE-12) and never include a 'board=' prefix.\n" +
		"- Approve tasks that meet every acceptance criterion and whose report shows tests/build verification. Reject tasks with concrete feedback when scope, API reuse, tests, or acceptance evidence is missing or wrong.\n" +
		"- Never approve or reject blocked, pending, running, done or failed tasks.\n"
	if early {
		reviewInstructions += "- This is an EARLY BRANCH REVIEW while other workers are still running. Decide the listed completed review tasks now; do NOT wait for unrelated tasks to finish, do NOT call finish_run, and do NOT submit a follow-up plan. Products of approved branches will be merged sequentially into the integration branch and dependent tasks will start from the updated base.\n"
	} else {
		reviewInstructions += "- After review_results: if any blocked or pending tasks remain, do NOT call finish_run or submit_plan; end your turn " +
			"with a short note and the run will continue when dependencies finish.\n" +
			"- If all tasks are done and the goal and acceptance criteria are met, call finish_run with a concise final summary.\n" +
			"- If new isolated work is genuinely required, call submit_plan ONCE with the next task pool.\n"
	}
	reviewInstructions += "- Do not call create_task to fix current run tasks.\n" +
		"- Keep tool-call arguments compact: do not include extra fields, task specs, or long prose in review_results/submit_plan."

	runReview := func(reviewEffort, extra, retryReason string) (agent.Result, error) {
		report := s.buildReviewReport(ctx)
		s.mu.Lock()
		before := len(s.messages)
		s.mu.Unlock()
		streamed := false
		s.resetTurnStop()
		rt := agent.New(agent.Config{
			AgentID: "master-review", SessionID: s.sessionID, RunID: runID, AttemptID: domain.NewID("att"),
			Pool: "review", ProfileName: s.profileLabel(), ProfileVersion: config.ProfileVersion(s.profile), RetryReason: retryReason,
			Model: model, Client: client, System: prompt.ReviewSystem(s.cfg, s.run) + extra,
			Effort: reviewEffort, MaxSteps: s.profile.Master.MaxSteps, Cwd: s.cwd, Mode: domain.ModePlan, Tools: reg, Events: s.bus,
			Permissions: tools.Env{Cwd: s.cwd, Mode: domain.ModePlan, Permissions: s.cfg.Permissions},
			OnMessage: func(msg domain.Message) {
				streamed = true
				s.mu.Lock()
				s.messages = append(s.messages, msg)
				_ = s.persistMessagesLocked(nil) // Retried and checked at the end of the turn.
				s.mu.Unlock()
			},
			StopAfterTools: func([]domain.Message) bool { return s.consumeTurnStop() },
		})
		res, runErr := rt.Run(ctx, []domain.Message{{
			ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
			Content: report + reviewInstructions + extra,
		}})
		s.mu.Lock()
		s.run.Usage.Add(res.Usage)
		for _, rec := range res.Records {
			s.run.Ledger.Add(rec)
			s.recordUsage(rec, rec.AgentID)
		}
		s.recordSpans(res.Spans)
		s.mu.Unlock()
		if runErr != nil {
			// Roll back partial streamed output from a failed review turn so a
			// retry starts from clean history.
			s.mu.Lock()
			if len(s.messages) > before {
				s.messages = s.messages[:before]
			}
			s.mu.Unlock()
			return res, runErr
		}
		s.mu.Lock()
		if !streamed {
			s.messages = append(s.messages, res.Messages...)
		}
		s.mu.Unlock()
		return res, nil
	}
	_, err = runReview(effort, "", "")
	if err != nil && ctx.Err() == nil && strings.Contains(strings.ToLower(err.Error()), "output limit") {
		retryEffort := effort
		if retryEffort == "high" || retryEffort == "ultra" {
			retryEffort = "medium"
		}
		reviewReason = "output_limit"
		extra := "\n\nIMPORTANT: the previous review response hit the output limit. Be concise: do not output long reasoning, do not restate task specs or diffs, and keep review_results/submit_plan arguments short. Make decisions now."
		_, err = runReview(retryEffort, extra, "output_limit")
	}
	err = errors.Join(err, s.persistMessages())
	s.save()
	if early && err == nil {
		s.publish("branch.reviewed", "early branch review completed", map[string]any{"run_id": runID})
	}
	return err
}

func (s *Service) buildReviewReport(ctx context.Context) string {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	var b strings.Builder
	fmt.Fprintf(&b, "Original goal: %s\n", firstNonEmpty(run.OriginalGoal, run.Goal))
	if strings.TrimSpace(run.PoolGoal) != "" && run.PoolGoal != firstNonEmpty(run.OriginalGoal, run.Goal) {
		fmt.Fprintf(&b, "Current pool goal: %s\n", run.PoolGoal)
	}
	if len(run.OriginalAcceptance) > 0 {
		fmt.Fprintf(&b, "Original acceptance criteria: %s\n", strings.Join(run.OriginalAcceptance, "; "))
	} else if run.Plan != nil && len(run.Plan.Acceptance) > 0 {
		fmt.Fprintf(&b, "Plan acceptance: %s\n", strings.Join(run.Plan.Acceptance, "; "))
	}
	if run.Plan != nil && len(run.Plan.Acceptance) > 0 && len(run.OriginalAcceptance) > 0 {
		fmt.Fprintf(&b, "Current pool acceptance: %s\n", strings.Join(run.Plan.Acceptance, "; "))
	}
	b.WriteString("\nReviewable tasks (status=review). Use these exact board_id values in review_results:\n")
	reviewable := 0
	for _, t := range run.Tasks {
		if t.Status != domain.TaskReview {
			continue
		}
		reviewable++
		fmt.Fprintf(&b, "- board_id=%s worker=%s title=%q\n", t.BoardID, t.WorkerID, t.Title)
		if len(t.Acceptance) > 0 {
			fmt.Fprintf(&b, "  acceptance: %s\n", strings.Join(t.Acceptance, "; "))
		}
		if t.Spec != "" {
			fmt.Fprintf(&b, "  task spec: %s\n", clipText(t.Spec, 500))
		}
		if t.Summary != "" {
			fmt.Fprintf(&b, "  summary: %s\n", clipText(t.Summary, 1200))
		}
		if t.Branch != "" {
			fmt.Fprintf(&b, "  branch: %s\n", t.Branch)
		}
		if run.IntegrationDir != "" && t.Commit != "" {
			repo := gitx.Repo{Dir: run.IntegrationDir}
			if files, err := repo.ShowFiles(ctx, t.Commit); err == nil && len(files) > 0 {
				fmt.Fprintf(&b, "  changed files: %s\n", strings.Join(files, ", "))
			}
			if stat, err := repo.ShowStat(ctx, t.Commit); err == nil && strings.TrimSpace(stat) != "" {
				fmt.Fprintf(&b, "  diff stat:\n%s\n", indentLines(clipText(strings.TrimRight(stat, "\n"), 1500), "    "))
			}
			if t.BaseCommit != "" {
				if patch, err := repo.ShowPatch(ctx, t.Commit); err == nil {
					// Small changes are shown in full; large ones rely on stat + files.
					if len(patch) <= 6000 {
						fmt.Fprintf(&b, "  diff:\n%s\n", indentLines(strings.TrimRight(patch, "\n"), "    "))
					}
				}
			}
		}
		if t.VerifyStatus != "" || t.VerifyOutput != "" {
			fmt.Fprintf(&b, "  deterministic verification: %s\n", t.VerifyStatus)
			if t.VerifyOutput != "" {
				fmt.Fprintf(&b, "%s\n", indentLines(clipText(t.VerifyOutput, 2500), "    "))
			}
		}
		if s.tasks == nil || t.BoardID == "" {
			continue
		}
		if results, err := s.tasks.Results(ctx, t.BoardID); err == nil && len(results) > 0 {
			latest := results[0]
			fmt.Fprintf(&b, "  result v%d (%s): %s\n", len(results), latest.Verdict, clipText(latest.Content, 2500))
		}
		if comments, err := s.tasks.Comments(ctx, t.BoardID); err == nil {
			for _, c := range comments {
				if strings.HasPrefix(c.Body, "SUGGESTION") {
					fmt.Fprintf(&b, "  worker suggestion (optional follow-up idea; NOT a failure or missing work of this task): %s\n", clipText(c.Body, 1200))
				}
			}
		}
	}
	if reviewable == 0 {
		b.WriteString("- (none)\n")
	}
	b.WriteString("\nOther tasks (NOT in review вЂ” never pass them to review_results):\n")
	other := 0
	for _, t := range run.Tasks {
		if t.Status == domain.TaskReview {
			continue
		}
		other++
		fmt.Fprintf(&b, "- board_id=%s status=%s worker=%s title=%q\n", t.BoardID, t.Status, t.WorkerID, t.Title)
		if t.Error != "" {
			fmt.Fprintf(&b, "  error: %s\n", clipText(t.Error, 300))
		}
		if t.Status == domain.TaskBlocked && s.tasks != nil && t.BoardID != "" {
			if bt, err := s.tasks.Get(ctx, t.BoardID); err == nil {
				for _, blocker := range bt.Blockers {
					if blocker.ResolvedAt == nil {
						fmt.Fprintf(&b, "  awaiting: %s (%s)\n", blocker.Reason, blocker.RefID)
					}
				}
			}
		}
	}
	if other == 0 {
		b.WriteString("- (none)\n")
	}
	if run.IntegrationVerifyStatus != "" || run.IntegrationVerifyOutput != "" {
		fmt.Fprintf(&b, "\nIntegration verification: %s\n", run.IntegrationVerifyStatus)
		if run.IntegrationVerifyOutput != "" {
			b.WriteString(indentLines(clipText(run.IntegrationVerifyOutput, 2500), "  "))
			b.WriteString("\n")
		}
	}
	return b.String()
}

func indentLines(text, prefix string) string {
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = prefix + lines[i]
	}
	return strings.Join(lines, "\n")
}

func (s *Service) resolveBoardTaskID(ctx context.Context, raw string) string {
	id := strings.TrimSpace(raw)
	id = strings.TrimPrefix(id, "board=")
	id = strings.TrimSpace(strings.Trim(id, "\"'"))
	if id == "" || s.tasks == nil {
		return id
	}
	if _, err := s.tasks.Get(ctx, id); err == nil {
		return id
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return id
	}
	for _, t := range s.run.Tasks {
		if strings.EqualFold(t.ID, id) || strings.EqualFold(t.Title, id) {
			return t.BoardID
		}
	}
	return id
}

func (s *Service) taskInCurrentRun(bt *tracker.Task) bool {
	if bt == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return false
	}
	if (bt.RunID != "" && bt.RunID != s.run.ID) || (bt.BatchID != "" && bt.BatchID != s.run.ID) {
		return false
	}
	if bt.RunID == s.run.ID || bt.BatchID == s.run.ID {
		return true
	}
	for _, t := range s.run.Tasks {
		if t.BoardID == bt.ID {
			return true
		}
	}
	return false
}

func (s *Service) reviewableBoardTask(ctx context.Context, rawID string) (*tracker.Task, error) {
	if s.tasks == nil {
		return nil, fmt.Errorf("task tracker unavailable")
	}
	boardID := s.resolveBoardTaskID(ctx, rawID)
	bt, err := s.tasks.Get(ctx, boardID)
	if err != nil {
		return nil, fmt.Errorf("task %s not found", boardID)
	}
	if !s.taskInCurrentRun(bt) {
		return nil, fmt.Errorf("task %s does not belong to this run", boardID)
	}
	if bt.Status != tracker.StatusReview {
		return nil, fmt.Errorf("task %s is %s, not review; only review tasks may be decided", boardID, bt.Status)
	}
	return bt, nil
}

func (s *Service) approveBoardTask(ctx context.Context, boardID, actor, feedback string) error {
	if s.tasks == nil {
		return fmt.Errorf("task tracker unavailable")
	}
	bt, err := s.reviewableBoardTask(ctx, boardID)
	if err != nil {
		return err
	}
	boardID = bt.ID
	s.mu.Lock()
	s.acquireDecisionHoldLocked()
	s.mu.Unlock()
	if _, err := s.tasks.TransitionAt(ctx, boardID, bt.Revision, tracker.StatusDone, actor, feedback); err != nil {
		return err
	}
	cleanupTaskCheckpoint(s.cwd, boardID)
	s.mu.Lock()
	for i := range s.run.Tasks {
		if s.run.Tasks[i].BoardID == boardID {
			s.run.Tasks[i].Status = domain.TaskDone
		}
	}
	s.mu.Unlock()
	s.save()
	return nil
}

func (s *Service) rejectBoardTask(ctx context.Context, boardID, actor, feedback string) error {
	if s.tasks == nil {
		return fmt.Errorf("task tracker unavailable")
	}
	bt, err := s.reviewableBoardTask(ctx, boardID)
	if err != nil {
		return err
	}
	boardID = bt.ID
	if _, err := s.tasks.TransitionAt(ctx, boardID, bt.Revision, tracker.StatusReady, actor, feedback); err != nil {
		return err
	}
	s.mu.Lock()
	for i := range s.run.Tasks {
		if s.run.Tasks[i].BoardID == boardID {
			s.run.Tasks[i].Status = domain.TaskPending
		}
	}
	if !s.earlyReview {
		s.newPool = true
	}
	s.mu.Unlock()
	s.save()
	return nil
}

func buildReport(run *domain.Run) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Goal: %s\n", run.Goal)
	if run.Plan != nil && len(run.Plan.Acceptance) > 0 {
		fmt.Fprintf(&b, "Acceptance: %s\n", strings.Join(run.Plan.Acceptance, "; "))
	}
	b.WriteString("\nTasks:\n")
	for _, t := range run.Tasks {
		fmt.Fprintf(&b, "- [%s] %s (%s) commit=%s error=%s\n", t.Status, t.ID+": "+t.Title, t.WorkerID, short(t.Commit, 8), t.Error)
		if t.Summary != "" {
			fmt.Fprintf(&b, "  summary: %s\n", clipText(t.Summary, 1200))
		}
		if t.Branch != "" {
			fmt.Fprintf(&b, "  branch: %s\n", t.Branch)
		}
	}
	return b.String()
}

func (s *Service) fail(msg string) {
	s.mu.Lock()
	if s.run != nil {
		s.run.Phase = domain.RunFailed
		s.run.Error = msg
	}
	s.running = false
	s.mu.Unlock()
	s.save()
	s.publish("run.phase_changed", "", map[string]any{"phase": domain.RunFailed, "error": msg})
}

func (s *Service) workerStrict(id string) (config.WorkerConfig, error) {
	for _, w := range s.profile.Workers {
		if w.ID == id {
			return w, nil
		}
	}
	return config.WorkerConfig{}, fmt.Errorf("worker profile %q not found", id)
}

func (s *Service) defaultWorker(kind string) config.WorkerConfig {
	if kind == "research" {
		for _, w := range s.profile.Workers {
			if w.ID == "researcher" {
				return w
			}
		}
	}
	for _, w := range s.profile.Workers {
		if w.ID == "coder" {
			return w
		}
	}
	for _, w := range s.profile.Workers {
		return w
	}
	return config.WorkerConfig{}
}

func (s *Service) worker(id string) (config.WorkerConfig, error) {
	for _, w := range s.profile.Workers {
		if w.ID == id {
			return w, nil
		}
	}
	if id == "" && len(s.profile.Workers) > 0 {
		return s.profile.Workers[0], nil
	}
	return config.WorkerConfig{}, fmt.Errorf("worker profile %q not found", id)
}

func (s *Service) runID() string {
	v, _ := s.runIDValue.Load().(string)
	return v
}

func (s *Service) runPhase() domain.RunPhase {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.run == nil {
		return ""
	}
	return s.run.Phase
}

func (s *Service) save() {
	s.mu.Lock()
	run := cloneRun(s.run)
	s.mu.Unlock()
	if run == nil || s.store == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.store.SaveRun(ctx, run)
}

func (s *Service) publish(typ, text string, payload any) {
	if s.bus == nil {
		return
	}
	s.bus.Publish(domain.Event{Time: time.Now(), SessionID: s.sessionID, RunID: s.runID(), Type: typ, Text: text, Payload: payload})
}

func cloneRun(r *domain.Run) *domain.Run {
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(r)
	var out domain.Run
	_ = json.Unmarshal(b, &out)
	return &out
}

func normalizeTasks(tasks []domain.Task) {
	for i := range tasks {
		if tasks[i].Status == "" {
			tasks[i].Status = domain.TaskPending
		}
	}
}

func findTask(tasks []domain.Task, id string) *domain.Task {
	for i := range tasks {
		if tasks[i].ID == id {
			return &tasks[i]
		}
	}
	return nil
}

func lastAssistant(msgs []domain.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == domain.RoleAssistant && strings.TrimSpace(msgs[i].Content) != "" {
			return msgs[i].Content
		}
	}
	return ""
}

func short(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}

func clipText(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func firstNonEmpty(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

func maxInt(v, min int) int {
	if v < min {
		return min
	}
	if v > 5 {
		return 5
	}
	return v
}

func errorString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
