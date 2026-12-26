package board

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/agent"
	"github.com/texhik/conclave/internal/conclave"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/mcp"
	"github.com/texhik/conclave/internal/prompt"
	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/tools"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/usage"
	"github.com/texhik/conclave/internal/verify"
)

type ClientFactory func(ref string) (llm.Client, llm.Model, error)

type Deps struct {
	Config               *config.Config
	Profile              config.Profile
	ProfileName          string
	Tracker              *tracker.Service
	Bus                  *event.Bus
	Cwd                  string
	Client               ClientFactory
	Usage                *usage.Service
	Questions            *questions.Service
	MCP                  *mcp.Manager
	ClaimScope           tracker.ClaimScope
	DisableContextBudget bool
}

type Status struct {
	Running   bool           `json:"running"`
	Active    int            `json:"active"`
	Workers   map[string]int `json:"workers"`
	Providers map[string]int `json:"providers,omitempty"`
	Waiting   string         `json:"waiting,omitempty"`
	LastError string         `json:"last_error,omitempty"`
	Since     time.Time      `json:"since,omitempty"`
}

type Runner struct {
	deps          Deps
	background    sync.WaitGroup
	mu            sync.Mutex
	run           bool
	active        map[string]int
	providers     map[string]int
	cancel        context.CancelFunc
	waiting       string
	lastError     string
	waitingSince  time.Time
	dispatchHolds int
	wake          chan struct{}
}

func New(d Deps) *Runner {
	return &Runner{deps: d, active: map[string]int{}, providers: map[string]int{}, wake: make(chan struct{}, 1)}
}

// Wake asks the scheduler to attempt dispatch immediately instead of waiting
// for its slow reconciliation tick. It is safe to call at any time.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// HoldDispatch temporarily prevents new claims while a review decision and its
// integration merge are applied. Running workers keep running. The returned
// function releases the hold exactly once and wakes the scheduler.
func (r *Runner) HoldDispatch() func() {
	r.mu.Lock()
	r.dispatchHolds++
	r.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			r.mu.Lock()
			if r.dispatchHolds > 0 {
				r.dispatchHolds--
			}
			r.mu.Unlock()
			r.Wake()
		})
	}
}

func (r *Runner) dispatchHeld() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.dispatchHolds > 0
}

func (r *Runner) Start(ctx context.Context) error {
	if r.deps.Tracker != nil && r.deps.Tracker.Binding().Status != tracker.BindingLinked {
		return tracker.ErrProjectBindingNeeded
	}
	r.mu.Lock()
	if r.run {
		r.mu.Unlock()
		return fmt.Errorf("queue is %w", domain.ErrAlreadyRunning)
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.run = true
	r.cancel = cancel
	r.waiting, r.lastError = "", ""
	r.waitingSince = time.Time{}
	select {
	case <-r.wake:
	default:
	}
	r.mu.Unlock()
	r.deps.Tracker.SetQueueRunning(context.Background(), true)
	r.publish("queue.changed", "queue started")
	r.background.Go(func() { r.loop(runCtx) })
	return nil
}

func (r *Runner) Pause() {
	r.mu.Lock()
	if r.cancel != nil {
		r.cancel()
	}
	r.run = false
	r.mu.Unlock()
	r.setWaiting("")
	r.deps.Tracker.SetQueueRunning(context.Background(), false)
	r.publish("queue.changed", "queue paused")
}

func (r *Runner) profileLabel() string {
	if strings.TrimSpace(r.deps.ProfileName) != "" {
		return r.deps.ProfileName
	}
	return "default"
}

func (r *Runner) Status() Status {
	r.mu.Lock()
	defer r.mu.Unlock()
	w := map[string]int{}
	for k, v := range r.active {
		w[k] = v
	}
	p := map[string]int{}
	for k, v := range r.providers {
		p[k] = v
	}
	return Status{Running: r.run, Active: sum(w), Workers: w, Providers: p, Waiting: r.waiting, LastError: r.lastError, Since: r.waitingSince}
}

func (r *Runner) setWaiting(reason string) {
	now := time.Now()
	var span *domain.MetricSpan
	r.mu.Lock()
	if r.waitingSince.IsZero() && reason != "" {
		r.waiting = reason
		r.waitingSince = now
		r.mu.Unlock()
		return
	}
	if r.waiting != reason || reason == "" {
		if !r.waitingSince.IsZero() {
			kind := "waiting_dependency"
			lower := strings.ToLower(r.waiting)
			if strings.Contains(lower, "slot") || strings.Contains(lower, "model") || strings.Contains(lower, "worker") {
				kind = "waiting_slot"
			}
			span = &domain.MetricSpan{
				Kind: "interval", Name: kind, Reason: r.waiting,
				StartedAt: r.waitingSince, EndedAt: now,
				DurationMS: now.Sub(r.waitingSince).Milliseconds(),
			}
		}
		r.waiting = reason
		if reason == "" {
			r.waitingSince = time.Time{}
		} else {
			r.waitingSince = now
		}
	}
	r.mu.Unlock()
	if span != nil && r.deps.Usage != nil && span.DurationMS > 0 {
		_ = r.deps.Usage.AddSpan(context.Background(), *span)
	}
}

func (r *Runner) recordError(err error) bool {
	if err == nil {
		return false
	}
	text := err.Error()
	r.mu.Lock()
	changed := r.lastError != text
	r.lastError = text
	r.mu.Unlock()
	return changed
}

func (r *Runner) clearError() {
	r.mu.Lock()
	r.lastError = ""
	r.mu.Unlock()
}

func (r *Runner) Running() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.run
}

func (r *Runner) loop(ctx context.Context) {
	defer func() {
		r.mu.Lock()
		r.run = false
		r.mu.Unlock()
		r.setWaiting("")
	}()
	var events <-chan domain.Event
	if r.deps.Bus != nil {
		ch, unsubscribe := r.deps.Bus.Subscribe()
		defer unsubscribe()
		events = ch
	}
	for {
		if ctx.Err() != nil {
			return
		}
		if r.tryDispatch(ctx) {
			continue
		}
	wait:
		for {
			select {
			case <-ctx.Done():
				return
			case <-r.wake:
				break wait
			case ev, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				if queueWakeEvent(ev.Type) {
					break wait
				}
			case <-time.After(10 * time.Second):
				break wait
			}
		}
	}
}

func queueWakeEvent(typ string) bool {
	switch typ {
	case "board.changed", "queue.changed", "task.finished", "plan.approved",
		"run.phase_changed", "question.answered", "merge.completed",
		"merge.conflict", "branch.reviewed":
		return true
	default:
		return false
	}
}

func (r *Runner) tryDispatch(ctx context.Context) bool {
	if r.dispatchHeld() {
		r.setWaiting("review decisions and integration merge in progress")
		return false
	}
	scope := r.deps.ClaimScope
	if scope == "" {
		scope = tracker.ProjectScope
	}
	waiting := ""
	for _, w := range r.deps.Profile.Workers {
		slots := []tracker.WorkerSlot{{ID: w.ID, Complexities: w.Complexity, Labels: nil}}
		task, err := r.deps.Tracker.ClaimNextWithCheck(ctx, scope, w.ID, slots, 15*time.Minute, func(t tracker.Task) error {
			attemptWorker := workerForAttempt(w, t.Attempts+1)
			if strings.TrimSpace(attemptWorker.Model) == "" {
				waiting = fmt.Sprintf("worker %s has no model for attempt %d", w.ID, t.Attempts+1)
				return fmt.Errorf("%s", waiting)
			}
			_, model, err := r.deps.Client(attemptWorker.Model)
			if err != nil {
				waiting = fmt.Sprintf("worker %s model %q unavailable before attempt %d: %v", w.ID, attemptWorker.Model, t.Attempts+1, err)
				return err
			}
			if !r.hasSlotFor(w, model.Provider) {
				waiting = fmt.Sprintf("no free slot for worker %s on provider %s", w.ID, model.Provider)
				return fmt.Errorf("no free slot")
			}
			return nil
		})
		if err != nil {
			if r.recordError(err) {
				r.publish("queue.error", "cannot claim task: "+err.Error())
			}
			continue
		}
		if task == nil {
			continue
		}
		attemptWorker := workerForAttempt(w, task.Attempts)
		client, model, err := r.deps.Client(attemptWorker.Model)
		if err != nil {
			// The check above just accepted the same task/model. This can only
			// happen if configuration changed concurrently.
			if r.recordError(err) {
				r.publish("queue.error", "cannot resolve model for "+task.ID+": "+err.Error())
			}
			_, _ = r.deps.Tracker.Transition(context.Background(), task.ID, tracker.StatusReady, w.ID)
			continue
		}
		r.addActive(w.ID, model.Provider)
		r.setWaiting("")
		r.clearError()
		r.publish("queue.changed", "task claimed: "+task.ID)
		r.background.Go(func() { r.execute(ctx, *task, w, attemptWorker, client, model, model.Provider) })
		return true
	}
	r.setWaiting(waiting)
	return false
}

func (r *Runner) hasSlotFor(w config.WorkerConfig, provider string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	limit := w.Instances
	if limit <= 0 {
		limit = 1
	}
	if r.active[w.ID] >= limit {
		return false
	}
	max := r.deps.Profile.Limits.MaxParallel
	if max > 0 && sum(r.active) >= max {
		return false
	}
	providerLimit := 0
	if r.deps.Config != nil {
		providerLimit = r.deps.Config.Providers[provider].MaxParallel
	}
	if providerLimit <= 0 {
		providerLimit = max
	}
	if providerLimit > 0 && r.providers[provider] >= providerLimit {
		return false
	}
	return true
}

func (r *Runner) addActive(workerID, provider string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.active[workerID]++
	if provider != "" {
		r.providers[provider]++
	}
}

func (r *Runner) removeActive(workerID, provider string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[workerID] > 0 {
		r.active[workerID]--
	}
	if provider != "" && r.providers[provider] > 0 {
		r.providers[provider]--
	}
}

func (r *Runner) execute(ctx context.Context, task tracker.Task, w config.WorkerConfig, attemptWorker config.WorkerConfig, client llm.Client, model llm.Model, provider string) {
	defer func() {
		r.removeActive(w.ID, provider)
		r.publish("queue.changed", "task finished: "+task.ID)
		r.Wake()
	}()
	active, err := r.deps.Tracker.TransitionAt(ctx, task.ID, task.Revision, tracker.StatusInProgress, w.ID, "")
	if err != nil || active.Status != tracker.StatusInProgress || active.Attempts != task.Attempts || active.ClaimOwner != w.ID {
		return
	}
	task = *active
	short := strings.ReplaceAll(task.ID, "-", "")
	agentID := "board-" + short
	modelName := attemptWorker.Model
	if model.Ref != "" {
		modelName = model.Ref
	}
	attempt, err := r.deps.Tracker.StartAttempt(ctx, task.ID, task.Attempts, agentID, w.ID, modelName)
	if err != nil {
		r.publish("queue.error", "cannot start attempt "+task.ID+": "+err.Error())
		_, _ = r.deps.Tracker.TransitionAt(context.Background(), task.ID, task.Revision, tracker.StatusReady, w.ID, "")
		return
	}
	runID := strings.TrimSpace(task.RunID)
	if runID == "" {
		runID = "board_" + short
	}
	profileVersion := config.ProfileVersion(r.deps.Profile)
	outcome := tracker.Outcome{
		TaskID: task.ID, AttemptID: attempt.ID, Owner: w.ID, Revision: task.Revision, AttemptNo: task.Attempts, RunID: runID,
		AgentID: agentID, Model: modelName, Effort: attemptWorker.Effort, Profile: r.profileLabel(), ProfileVersion: profileVersion, StartedAt: time.Now(),
	}
	fail := func(err error) { r.fail(ctx, outcome, err) }
	repoDir, err := gitx.ResolveRepo(ctx, r.deps.Cwd, append(append([]string{}, task.WriteScope...), task.Component, task.Title, task.Description)...)
	if err != nil {
		fail(err)
		return
	}
	repo := gitx.Repo{Dir: repoDir}
	boardDir := filepath.Join(r.deps.Cwd, ".conclave", "board", filepath.Base(repoDir))
	if err := os.MkdirAll(boardDir, 0o755); err == nil {
		_ = os.WriteFile(filepath.Join(boardDir, ".gitignore"), []byte("*\n"), 0o644)
	}
	initial := domain.Message{
		ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
		Content: "Execute this project task. Inspect the worktree, implement the change, verify it, and leave the result committed.",
	}
	var base, branch, dir string
	var history []domain.Message
	var previousVerifyDigest, previousVerifySummary string
	checkpoint, resumed := loadTaskCheckpoint(ctx, r.deps.Cwd, boardDir, task.ID)
	if !resumed && taskCheckpointExists(boardDir, task.ID) {
		r.deps.Tracker.AddComment(context.Background(), task.ID, "queue", "ignored checkpoint because its worktree or repository path is outside this workspace")
	}
	if resumed {
		dir, branch, base = checkpoint.Dir, checkpoint.Branch, checkpoint.Base
		previousVerifyDigest, previousVerifySummary = checkpoint.VerifyDigest, checkpoint.VerifySummary
		history = repairCheckpointMessages(checkpoint.Messages)
		if len(history) == 0 {
			history = []domain.Message{initial}
		}
		history = append(history, domain.Message{
			ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
			Content: "Continue from the existing worktree state. Do not repeat tool calls that already ran or write outside write_scope; if a required file is outside your scope, stop and report the exact blocker instead of retrying it.",
		})
		r.deps.Tracker.AddComment(context.Background(), task.ID, "queue", "resuming interrupted attempt in "+dir)
		r.publish("board.changed", "task resumed: "+task.ID)
	} else if oldDir, oldBranch, ok := findExistingWorktree(ctx, r.deps.Cwd, boardDir, task.ID, repoDir); ok {
		// Worktrees created before checkpoint support are still useful: keep
		// their files and ask the agent to continue instead of starting over.
		dir, branch = oldDir, oldBranch
		if head, herr := (gitx.Repo{Dir: dir}).Head(ctx); herr == nil {
			base = head
		}
		history = []domain.Message{initial, {
			ID: domain.NewID("msg"), Role: domain.RoleUser, CreatedAt: time.Now(),
			Content: "This task was interrupted. Continue from the existing worktree state; inspect what is already done and finish the remaining work without starting over. Do not write outside write_scope; if blocked, report the exact blocker instead of retrying it.",
		}}
		resumed = true
		r.deps.Tracker.AddComment(context.Background(), task.ID, "queue", "resuming existing worktree "+dir)
		r.publish("board.changed", "task resumed: "+task.ID)
	} else {
		if task.BaseCommit != "" && repo.HasCommit(ctx, task.BaseCommit) {
			base = task.BaseCommit
		} else {
			base, err = repo.Snapshot(ctx)
			if err != nil {
				fail(err)
				return
			}
		}
		branch = fmt.Sprintf("conclave/board/%s-a%d", task.ID, task.Attempts)
		dir = filepath.Join(boardDir, fmt.Sprintf("%s-a%d", task.ID, task.Attempts))
		if err := repo.WorktreeAdd(ctx, dir, branch, base); err != nil {
			fail(err)
			return
		}
		history = []domain.Message{initial}
	}
	history = compactCheckpointHistory(history, model.Context)
	taskDomain := domain.Task{ID: task.ID, Title: task.Title, Spec: task.Description, Acceptance: task.Acceptance, WriteScope: task.WriteScope, WorkerID: w.ID, Model: attemptWorker.Model}
	system := prompt.WorkerSystem(r.deps.Config, taskDomain, attemptWorker, dir)
	if task.Context != "" {
		system += "\n\nTask context:\n" + task.Context
	}
	if comments, cerr := r.deps.Tracker.Comments(ctx, task.ID); cerr == nil {
		var notes []string
		for _, c := range comments {
			if c.Author == "queue" || c.Author == w.ID || strings.HasPrefix(c.Author, "board-") {
				continue
			}
			if strings.TrimSpace(c.Body) != "" {
				notes = append(notes, c.Author+": "+clipString(c.Body, 1200))
			}
		}
		if len(notes) > 4 {
			notes = notes[len(notes)-4:]
		}
		if len(notes) > 0 {
			system += "\n\nRecent task comments:\n- " + strings.Join(notes, "\n- ")
		}
	}
	readOnly := attemptWorker.Access(r.deps.Config.Permissions) != config.Write
	if resumed {
		if discarded, cerr := (gitx.Repo{Dir: dir}).DiscardOutsideScopes(ctx, base, task.WriteScope, readOnly); cerr != nil {
			r.deps.Tracker.AddComment(context.Background(), task.ID, "queue", "could not clean previous attempt worktree: "+cerr.Error())
		} else if len(discarded) > 0 {
			r.deps.Tracker.AddComment(context.Background(), task.ID, "queue", "discarded out-of-scope changes from previous attempt: "+strings.Join(discarded, ", "))
		}
	}
	outcome.Branch = branch
	r.publish("board.changed", "task started: "+task.ID)
	cp := &taskCheckpoint{
		TaskID: task.ID, RepoDir: repoDir, Branch: branch, Dir: dir, Base: base,
		Messages:     append([]domain.Message(nil), history...),
		VerifyDigest: previousVerifyDigest, VerifySummary: previousVerifySummary,
	}
	r.saveCheckpoint(boardDir, cp, runID, attempt.ID, agentID)
	rt := agent.New(agent.Config{
		AgentID: agentID, SessionID: task.OriginSessionID, RunID: runID, AttemptID: attempt.ID, Pool: "board", TaskID: task.ID,
		ProfileName: r.profileLabel(), ProfileVersion: profileVersion,
		Model: model, Client: client, System: system, Effort: attemptWorker.Effort, MaxSteps: attemptWorker.MaxSteps,
		DisableContextBudget: r.deps.DisableContextBudget,
		Cwd:                  dir, Mode: domain.ModeBuild, Tools: boardTools(r.deps.Tracker, r.deps.Questions, r.deps.Config, r.deps.MCP, attemptWorker, dir), Events: r.deps.Bus,
		Permissions: tools.Env{Cwd: dir, Mode: domain.ModeBuild, Permissions: r.deps.Config.Permissions, WriteScope: task.WriteScope, ReadOnly: readOnly},
		OnEvent: func(ev domain.Event) {
			r.logEvent(attempt.ID, task.ID, ev)
		},
		OnMessage: func(msg domain.Message) {
			cp.Messages = append(cp.Messages, msg)
			r.saveCheckpoint(boardDir, cp, runID, attempt.ID, agentID)
		},
	})
	taskCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	heartbeat := make(chan struct{})
	r.background.Go(func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-heartbeat:
				return
			case <-t.C:
				if err := r.deps.Tracker.Heartbeat(taskCtx, task.ID, w.ID, task.Revision, 15*time.Minute); err != nil {
					cancel()
					return
				}
			case <-taskCtx.Done():
				return
			}
		}
	})
	defer close(heartbeat)
	res, runErr := rt.Run(taskCtx, history)
	current, err := r.deps.Tracker.Get(context.Background(), task.ID)
	if err != nil || current.Revision != task.Revision {
		if err == nil && current.Attempts == task.Attempts && (current.Status == tracker.StatusNeedsPlanning || current.Status == tracker.StatusBlocked) {
			r.deps.Tracker.FinishAttempt(context.Background(), attempt.ID, string(current.Status), branch, "")
		}
		return
	}
	cleanCtx, cleanCancel := context.WithTimeout(context.Background(), 30*time.Second)
	if discarded, cerr := (gitx.Repo{Dir: dir}).DiscardOutsideScopes(cleanCtx, base, task.WriteScope, readOnly); cerr != nil {
		r.deps.Tracker.Log(cleanCtx, task.ID, attempt.ID, "warn", "error", "could not discard out-of-scope changes: "+cerr.Error())
		if runErr == nil {
			runErr = fmt.Errorf("cannot verify worktree scope: %w", cerr)
		}
	} else if len(discarded) > 0 {
		r.deps.Tracker.Log(cleanCtx, task.ID, attempt.ID, "warn", "error", "discarded changes outside write_scope: "+strings.Join(discarded, ", "))
	}
	cleanCancel()
	if r.deps.Usage != nil {
		for _, rec := range res.Records {
			_ = r.deps.Usage.Add(context.Background(), usage.Record{
				RunID: runID, Pool: "board", SessionID: task.OriginSessionID, TaskID: task.ID, AttemptID: attempt.ID, AgentID: agentID,
				Provider: rec.Provider, Model: rec.Model, Source: "worker",
				Step: rec.Step, RequestID: rec.RequestID, Effort: rec.Effort, Profile: rec.Profile, ProfileVersion: rec.ProfileVersion,
				StartedAt: rec.StartedAt, DurationMS: rec.DurationMS, SlotWaitMS: rec.SlotWaitMS, FirstTokenMS: rec.FirstTokenMS,
				Outcome: rec.Outcome, RetryReason: rec.RetryReason, ParentStep: rec.ParentStep, TransportRetries: rec.TransportRetries,
				InputTokens: rec.InputTokens, OutputTokens: rec.OutputTokens,
				CachedTokens: rec.CachedTokens, ReasoningTokens: rec.ReasoningTokens,
				Requests: rec.Requests, LastContext: rec.LastContext, ContextWindow: rec.ContextWindow,
			})
		}
		for _, sp := range res.Spans {
			if sp.RunID == "" {
				sp.RunID = runID
			}
			if sp.Pool == "" {
				sp.Pool = "board"
			}
			if sp.SessionID == "" {
				sp.SessionID = task.OriginSessionID
			}
			_ = r.deps.Usage.AddSpan(context.Background(), sp)
		}
	}
	if runErr != nil || ctx.Err() != nil {
		var scopeBlocked *agent.ScopeBlockedError
		if errors.As(runErr, &scopeBlocked) && task.Attempts < 2 {
			r.appendCheckpointFeedback(boardDir, cp, "Previous attempt exceeded its access. Stay within write_scope. Use create_fixture and run_check only if available. Report missing access as a blocker.")
		}
		fail(runErr)
		return
	}
	if readOnly {
		vres := verify.Result{Status: verify.StatusNotApplicable, ManualEvidence: append([]string(nil), task.Verification...)}
		outcome.VerifyStatus, outcome.VerifyOutput = vres.Status, verify.Format(vres, 12000)
	} else {
		verifyCtx, verifyCancel := context.WithTimeout(taskCtx, verify.DefaultTimeout*2+30*time.Second)
		vres := verify.RunForTask(verifyCtx, r.deps.Config, dir, task.Verification, task.Kind == "research")
		verifyCancel()
		if ctx.Err() != nil {
			fail(ctx.Err())
			return
		}
		vtext := verify.Format(vres, 12000)
		outcome.VerifyStatus, outcome.VerifyOutput = vres.Status, vtext
		if !vres.OK() {
			r.deps.Tracker.Log(context.Background(), task.ID, attempt.ID, "warn", "error", vtext)
			firstLine := strings.SplitN(vtext, "\n", 2)[0]
			digest := verificationDigest(taskCtx, gitx.Repo{Dir: dir}, base)
			if cp != nil && cp.VerifyDigest != "" && cp.VerifyDigest == digest && cp.VerifySummary == firstLine {
				outcome.To = tracker.StatusBlocked
				outcome.Summary = "verification failed again without new changes: " + firstLine + "; inspect the diagnostics and change the approach before retrying"
				outcome.RetryReason = "verification_unchanged"
				r.finalize(outcome)
				return
			}
			if cp != nil {
				cp.VerifyDigest, cp.VerifySummary = digest, firstLine
				r.appendCheckpointFeedback(boardDir, cp, "Deterministic verification failed. Only the current diagnostics and changed code matter; do not repeat an unchanged retry.\n"+vtext+"\nChanged files: "+strings.Join(verificationFiles(taskCtx, gitx.Repo{Dir: dir}, base), ", "))
			}
			fail(fmt.Errorf("verification failed: %s", firstLine))
			return
		}
	}
	wtRepo := gitx.Repo{Dir: dir}
	summary := lastAssistant(res.Messages)
	if summary == "" {
		summary = "implemented"
	}
	parent, err := wtRepo.Head(taskCtx)
	if err != nil {
		fail(err)
		return
	}
	outcome.To, outcome.Summary = tracker.StatusReview, summary
	if readOnly {
		outcome.Commit = parent
	}
	if err = r.deps.Tracker.PrepareCommit(taskCtx, outcome, dir, parent); err != nil {
		fail(err)
		return
	}
	if !readOnly {
		commit, err := wtRepo.CommitScoped(taskCtx, "board: "+task.ID+" "+task.Title+"\n\nConclave-Attempt: "+attempt.ID, task.WriteScope)
		if err != nil {
			// A cancelled Git process may already have advanced HEAD.
			if head, e := wtRepo.Head(context.Background()); e == nil && head == parent {
				fail(err)
			} else {
				r.publish("queue.error", "commit requires recovery: "+task.ID)
			}
			return
		}
		outcome.Commit = commit
		if err = r.deps.Tracker.PrepareCommit(context.Background(), outcome, dir, parent); err != nil {
			r.publish("queue.error", "cannot record commit for "+task.ID+": "+err.Error())
			return
		}
	}
	r.finalize(outcome)
}

func clipString(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "\n...[truncated]"
}

func (r *Runner) appendCheckpointFeedback(boardDir string, cp *taskCheckpoint, text string) {
	if cp == nil || strings.TrimSpace(text) == "" {
		return
	}
	cp.Messages = append(cp.Messages, domain.Message{
		ID: domain.NewID("msg"), Role: domain.RoleUser, Content: text, CreatedAt: time.Now(),
	})
	saveTaskCheckpoint(boardDir, cp)
}

func (r *Runner) saveCheckpoint(boardDir string, cp *taskCheckpoint, runID, attemptID, agentID string) {
	if cp == nil {
		return
	}
	start := time.Now()
	saveTaskCheckpoint(boardDir, cp)
	if r.deps.Usage == nil {
		return
	}
	size := int64(0)
	if info, err := os.Stat(checkpointPath(boardDir, cp.TaskID)); err == nil {
		size = info.Size()
	}
	now := time.Now()
	_ = r.deps.Usage.AddSpan(context.Background(), domain.MetricSpan{
		Kind: "checkpoint", Name: cp.TaskID, RunID: runID, Pool: "board", TaskID: cp.TaskID,
		AttemptID: attemptID, AgentID: agentID, StartedAt: start, EndedAt: now,
		DurationMS: now.Sub(start).Milliseconds(), SizeAfter: size, Outcome: "written",
	})
}

func (r *Runner) logEvent(attemptID, taskID string, ev domain.Event) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	switch ev.Type {
	case "assistant.completed":
		if msg, ok := ev.Payload.(domain.Message); ok && strings.TrimSpace(msg.Content) != "" {
			r.deps.Tracker.Log(ctx, taskID, attemptID, "info", "assistant", msg.Content)
		}
	case "tool.started":
		if p, ok := ev.Payload.(map[string]any); ok {
			if call, ok := p["call"].(domain.ToolCall); ok {
				r.deps.Tracker.Log(ctx, taskID, attemptID, "info", "tool_call", call.Name+" "+call.Arguments)
			}
		}
	case "tool.completed":
		r.deps.Tracker.Log(ctx, taskID, attemptID, "info", "tool_result", ev.Text)
	case "tool.failed", "agent.error":
		r.deps.Tracker.Log(ctx, taskID, attemptID, "error", "error", ev.Text)
	}
}

const maxTaskRetries = 3

func workerForAttempt(w config.WorkerConfig, attempt int) config.WorkerConfig {
	if attempt <= 1 {
		return w
	}
	if strings.TrimSpace(w.RetryModel) != "" {
		w.Model = w.RetryModel
	}
	if strings.TrimSpace(w.RetryEffort) != "" {
		w.Effort = w.RetryEffort
	}
	return w
}

func (r *Runner) finalize(o tracker.Outcome) {
	if _, err := r.deps.Tracker.FinalizeAttempt(context.Background(), o); err != nil {
		r.publish("queue.error", "cannot finalize "+o.TaskID+": "+err.Error())
		return
	}
	if r.deps.Usage == nil {
		return
	}
	ended := time.Now()
	started := o.StartedAt
	if started.IsZero() {
		started = ended
	}
	_ = r.deps.Usage.AddSpan(context.Background(), domain.MetricSpan{
		Kind: "attempt", Name: "worker", RunID: o.RunID, Pool: "board", TaskID: o.TaskID, AttemptID: o.AttemptID,
		AgentID: o.AgentID, Provider: splitProvider(o.Model), Model: o.Model, Worker: o.Owner, Effort: o.Effort,
		Profile: o.Profile, ProfileVersion: o.ProfileVersion, StartedAt: started, EndedAt: ended,
		DurationMS: ended.Sub(started).Milliseconds(), Outcome: string(o.To), Reason: o.RetryReason,
		ErrorCount: boolInt(o.To != tracker.StatusReview), TransportRetries: 0,
	})
}

func splitProvider(ref string) string {
	if provider, _, ok := strings.Cut(ref, "/"); ok {
		return provider
	}
	return ""
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (r *Runner) fail(ctx context.Context, o tracker.Outcome, err error) {
	var scopeBlocked *agent.ScopeBlockedError
	var scopeErr *tools.ScopeError
	o.To = tracker.StatusReady
	switch {
	case ctx.Err() != nil:
		o.Cancelled, o.Summary, o.RetryReason = true, "cancelled", "cancelled"
	case errors.Is(err, agent.ErrContextBudget):
		o.To, o.Summary, o.RetryReason = tracker.StatusBlocked, "context budget cannot fit mandatory task input: "+err.Error(), "context_budget"
	case errors.As(err, &scopeBlocked) && o.AttemptNo < 2:
		o.Summary, o.RetryReason = "write_scope violation; retrying once from checkpoint with scope guidance", "write_scope"
	case errors.As(err, &scopeBlocked) || errors.As(err, &scopeErr):
		o.To, o.Summary, o.RetryReason = tracker.StatusBlocked, "blocked by write_scope/read-only restriction: "+err.Error(), "write_scope"
	case llm.IsTransient(err):
		o.To, o.Summary, o.RetryReason = tracker.StatusBlocked, "provider temporarily unavailable after per-request retries: "+err.Error(), "transient"
	case o.AttemptNo <= maxTaskRetries:
		o.Summary = fmt.Sprintf("attempt %d/%d failed: %s; retrying from checkpoint", o.AttemptNo, maxTaskRetries+1, err.Error())
		o.RetryReason = retryReason(err)
	default:
		o.To, o.Summary, o.RetryReason = tracker.StatusBacklog, fmt.Sprintf("failed after %d attempts: %s", o.AttemptNo, err.Error()), retryReason(err)
	}
	r.finalize(o)
}

func verificationDigest(ctx context.Context, repo gitx.Repo, base string) string {
	h := sha256.New()
	if diff, err := repo.Diff(ctx, base); err == nil {
		h.Write([]byte(diff))
	}
	if status, err := repo.StatusPorcelain(ctx); err == nil {
		h.Write([]byte{0})
		h.Write([]byte(status))
	}
	if untracked, err := repo.Untracked(ctx); err == nil {
		h.Write([]byte{0})
		h.Write([]byte(strings.Join(untracked, "\n")))
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

func verificationFiles(ctx context.Context, repo gitx.Repo, base string) []string {
	files, _ := repo.ChangedFrom(ctx, base)
	untracked, _ := repo.Untracked(ctx)
	files = append(files, untracked...)
	if len(files) == 0 {
		return []string{"(none)"}
	}
	return files
}

func retryReason(err error) string {
	if err == nil {
		return ""
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "output limit"):
		return "output_limit"
	case strings.Contains(text, "verification failed"):
		return "verification_failed"
	case strings.Contains(text, "timeout") || strings.Contains(text, "timed out") || errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case strings.Contains(text, "context window"):
		return "context_limit"
	case errors.Is(err, context.Canceled):
		return "cancelled"
	default:
		return "attempt_failed"
	}
}

func (r *Runner) publish(typ, text string) {
	if r.deps.Bus != nil {
		r.deps.Bus.Publish(domain.Event{Time: time.Now(), Type: typ, Text: text})
	}
}

func sum(m map[string]int) int {
	n := 0
	for _, v := range m {
		n += v
	}
	return n
}

func boardTools(tr *tracker.Service, qsvc *questions.Service, cfg *config.Config, mcpMgr *mcp.Manager, w config.WorkerConfig, dir string) *tools.Registry {
	reg := tools.WorkerRegistry(cfg, w, dir)
	readOnly := w.Access(cfg.Permissions) != config.Write
	if mcpMgr != nil && !readOnly {
		mcpMgr.AddTo(reg)
	}
	taskTools := conclave.TaskTools(tr)
	if readOnly {
		taskTools = conclave.ReadOnlyTaskTools(tr)
	}
	for _, tool := range taskTools {
		reg.Add(tool)
	}
	if qsvc != nil && !readOnly {
		reg.Add(questions.AskTool{Svc: qsvc, Autonomous: true})
	}
	return reg
}

func lastAssistant(msgs []domain.Message) string {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == domain.RoleAssistant && strings.TrimSpace(msgs[i].Content) != "" {
			return msgs[i].Content
		}
	}
	return ""
}
