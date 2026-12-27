package conclave

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

func b5Config(model string) *config.Config {
	return &config.Config{Providers: map[string]config.Provider{"fake": {
		BaseURL: "http://fake", MaxParallel: 1, Models: map[string]config.Model{"m": {Context: 100000, Capabilities: config.Capabilities{Tools: true}}},
	}}}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

func TestReconcileSnapshotReadyRunning(t *testing.T) {
	dir, tr := featureRepo(t)
	cfg := b5Config("fake/m")
	profile := config.Profile{
		Master:  config.AgentConfig{Model: "fake/m"},
		Agent:   config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	svc := New(Deps{Config: cfg, Profile: profile, Tasks: tr, SessionID: "ses_reconcile", Cwd: dir})
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "ready", Status: tracker.StatusReady, RunID: svc.run.ID, BatchID: svc.run.ID})
	svc.mu.Lock()
	svc.run.Phase = domain.RunRunning
	svc.run.Tasks = []domain.Task{{ID: task.ID, BoardID: task.ID, Status: domain.TaskPending}}
	svc.mu.Unlock()
	var queueRunning atomic.Bool
	svc.queueStatus = func() QueueState { return QueueState{Running: queueRunning.Load()} }
	state := svc.Reconcile(t.Context())
	if state.Action != "start" || state.Code != "ready" || len(state.Ready) != 1 || state.Ready[0] != task.ID {
		t.Fatalf("ready reconcile = %+v", state)
	}
	if len(state.Workers) != 1 || !state.Workers[0].Available || len(state.Providers) != 1 || !state.Providers[0].Available {
		t.Fatalf("availability = %+v %+v", state.Workers, state.Providers)
	}
	if !containsString(state.AllowedActions, "pause") || state.Since.IsZero() {
		t.Fatalf("actions/since = %+v %v", state.AllowedActions, state.Since)
	}
	queueRunning.Store(true)
	state = svc.Reconcile(t.Context())
	if state.Action != "wait" || state.Code != "slots" {
		t.Fatalf("waiting reconcile = %+v", state)
	}
	claimed, err := tr.ClaimNextIn(t.Context(), tracker.RunScope(svc.run.ID), "coder", []tracker.WorkerSlot{{ID: "coder", Complexities: []int{1}}}, time.Minute)
	if err != nil || claimed == nil {
		t.Fatalf("claim: %v", err)
	}
	state = svc.Reconcile(t.Context())
	if state.Action != "wait" || state.Code != "running" || len(state.Running) != 1 || !state.Running[0].LeaseActive {
		t.Fatalf("running reconcile = %+v", state)
	}
}

func TestReconcileQuestionWaitThenStart(t *testing.T) {
	dir, _ := featureRepo(t)
	st, err := store.Open(filepath.Join(t.TempDir(), "questions.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	qsvc, err := questions.New(st.DB(), tr, event.New())
	if err != nil {
		t.Fatal(err)
	}
	cfg := b5Config("fake/m")
	profile := config.Profile{
		Master: config.AgentConfig{Model: "fake/m"}, Agent: config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	svc := &Service{cfg: cfg, profile: profile, tasks: tr, questions: qsvc, sessionID: "ses_q", cwd: dir,
		run: &domain.Run{ID: "run_q", Phase: domain.RunRunning, MaxIterations: 3}}
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "question", Status: tracker.StatusReady, RunID: "run_q", BatchID: "run_q", Complexity: 1})
	svc.run.Tasks = []domain.Task{{ID: task.ID, BoardID: task.ID, Status: domain.TaskPending, Complexity: 1, WorkerID: "coder"}}
	set, err := qsvc.Create(t.Context(), questions.Set{TaskID: task.ID, Title: "Need input", Questions: []questions.Question{{ID: "q1", Text: "Which?", Type: "text", Required: true}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	state := svc.Reconcile(t.Context())
	if state.Action != "wait" || state.Code != "questions" || len(state.Questions) != 1 || state.Questions[0].ID != set.ID {
		t.Fatalf("question reconcile = %+v", state)
	}
	if !containsString(state.AllowedActions, "answer_questions") || len(state.Blocked) != 1 {
		t.Fatalf("question actions = %+v", state)
	}
	if _, err := qsvc.Answer(t.Context(), set.ID, map[string]questions.Question{"q1": {ID: "q1", CustomText: "yes"}}, "human"); err != nil {
		t.Fatal(err)
	}
	state = svc.Reconcile(t.Context())
	if state.Action != "start" || state.Code != "ready" || len(state.Ready) != 1 || state.Ready[0] != task.ID {
		t.Fatalf("after answer reconcile = %+v", state)
	}
	var starts atomic.Int32
	svc.startQueue = func(context.Context) error { starts.Add(1); return nil }
	svc.queueStatus = func() QueueState { return QueueState{} }
	wakeCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svc.Wake(wakeCtx); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 {
		t.Fatalf("Wake started queue %d times", starts.Load())
	}
}

func TestReconcileMissingModelBeforeWork(t *testing.T) {
	dir, tr := featureRepo(t)
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", MaxParallel: 1, Models: map[string]config.Model{"m": {Context: 100000}}}}}
	profile := config.Profile{
		Master: config.AgentConfig{Model: "fake/m"}, Agent: config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "missing/model", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	run := &domain.Run{ID: "run_missing", Phase: domain.RunRunning, MaxIterations: 3}
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "missing", Status: tracker.StatusReady, RunID: run.ID, BatchID: run.ID})
	run.Tasks = []domain.Task{{ID: task.ID, BoardID: task.ID, Status: domain.TaskPending, Complexity: 1, WorkerID: "coder"}}
	svc := &Service{cfg: cfg, profile: profile, tasks: tr, sessionID: "ses_missing", cwd: dir, run: run}
	state := svc.Reconcile(t.Context())
	if state.Action != "stop" || state.Code != "missing_model" || !strings.Contains(state.Reason, `model "missing/model" unavailable`) {
		t.Fatalf("missing model reconcile = %+v", state)
	}
	if len(state.Workers) != 1 || state.Workers[0].Available || !strings.Contains(state.Workers[0].Reason, "missing/model") {
		t.Fatalf("worker availability = %+v", state.Workers)
	}
	got, _ := tr.Get(t.Context(), task.ID)
	if got.Status != tracker.StatusReady || got.Attempts != 0 {
		t.Fatalf("missing model consumed attempt: %+v", got)
	}
}

func TestReconcileRejectsModelWithoutToolsCompatibility(t *testing.T) {
	dir, tr := featureRepo(t)
	cfg := b5Config("fake/m")
	cfg.Providers["fake"].Models["m"] = config.Model{Context: 100000, Capabilities: config.Capabilities{Tools: false}}
	profile := config.Profile{
		Master:  config.AgentConfig{Model: "fake/m"},
		Agent:   config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	svc := New(Deps{Config: cfg, Profile: profile, Tasks: tr, SessionID: "ses_no_tools", Cwd: dir})
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "ready", Status: tracker.StatusReady, RunID: svc.run.ID, BatchID: svc.run.ID})
	state := svc.Reconcile(t.Context())
	if state.Action != "stop" || state.Code != "missing_model" || !strings.Contains(state.Reason, "tools capability") {
		t.Fatalf("reconcile without tools = %+v", state)
	}
	got, _ := tr.Get(t.Context(), task.ID)
	if got.Attempts != 0 || got.Status != tracker.StatusReady {
		t.Fatalf("incompatible model consumed work: %+v", got)
	}
}

func TestResumeClearsOldErrorAndStartsQueueOnce(t *testing.T) {
	dir, tr := featureRepo(t)
	svc := &Service{
		cfg: b5Config("fake/m"), profile: config.Profile{Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m"}}},
		tasks: tr, sessionID: "ses_resume", cwd: dir,
		run: &domain.Run{ID: "run_resume", Phase: domain.RunPaused, Error: "old failure", Tasks: []domain.Task{{ID: "T-1", BoardID: "T-1", Status: domain.TaskPending}}},
	}
	var starts atomic.Int32
	queueRunning := false
	svc.startQueue = func(ctx context.Context) error {
		if queueRunning {
			return domain.ErrAlreadyRunning
		}
		starts.Add(1)
		queueRunning = true
		return nil
	}
	svc.queueStatus = func() QueueState { return QueueState{Running: queueRunning} }
	if err := svc.Resume(context.Background()); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 || svc.Snapshot().Run.Error != "" || svc.Snapshot().Run.Phase != domain.RunRunning {
		t.Fatalf("resume = starts %d error %q phase %s", starts.Load(), svc.Snapshot().Run.Error, svc.Snapshot().Run.Phase)
	}
	// A second watcher launch is benignly rejected instead of starting a duplicate.
	if err := svc.launchWatcher(context.Background()); err == nil || !errors.Is(err, domain.ErrAlreadyRunning) {
		t.Fatalf("second watcher error = %v", err)
	}
	if err := svc.Pause(); err != nil {
		t.Fatal(err)
	}
}

func TestRetryReviewStartsQueueAndClearsError(t *testing.T) {
	dir, tr := featureRepo(t)
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "review", Status: tracker.StatusReview, RunID: "run_retry", BatchID: "run_retry"})
	svc := &Service{
		cfg: b5Config("fake/m"), profile: config.Profile{Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m"}}},
		tasks: tr, sessionID: "ses_retry", cwd: dir,
		run: &domain.Run{ID: "run_retry", Phase: domain.RunFailed, Error: "old review error", Tasks: []domain.Task{{ID: task.ID, BoardID: task.ID, Status: domain.TaskReview}}},
	}
	var starts atomic.Int32
	queueRunning := false
	svc.startQueue = func(ctx context.Context) error {
		if queueRunning {
			return domain.ErrAlreadyRunning
		}
		starts.Add(1)
		queueRunning = true
		return nil
	}
	svc.queueStatus = func() QueueState { return QueueState{Running: queueRunning} }
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := svc.RetryReview(cancelCtx); err != nil {
		t.Fatal(err)
	}
	if starts.Load() != 1 || svc.Snapshot().Run.Error != "" || svc.Snapshot().Run.Phase != domain.RunRunning {
		t.Fatalf("retry review = starts %d error %q phase %s", starts.Load(), svc.Snapshot().Run.Error, svc.Snapshot().Run.Phase)
	}
}

func TestRestartReconcileResumesOnce(t *testing.T) {
	dir, tr := featureRepo(t)
	path := filepath.Join(t.TempDir(), "restart.db")
	st, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	cfg := b5Config("fake/m")
	profile := config.Profile{
		Master: config.AgentConfig{Model: "fake/m"}, Agent: config.AgentConfig{Model: "fake/m"},
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	first := New(Deps{Config: cfg, Profile: profile, Tasks: tr, Store: st, SessionID: "ses_restart", Cwd: dir})
	first.mu.Lock()
	first.run = &domain.Run{ID: "run_restart", SessionID: "ses_restart", Phase: domain.RunRunning, Goal: "restart test", MaxIterations: 3, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	first.mu.Unlock()
	first.save()
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	task := createTrackerTask(t, tr, tracker.CreateInput{Title: "ready", Status: tracker.StatusReady, RunID: "run_restart", BatchID: "run_restart"})
	st, err = store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	var starts atomic.Int32
	queueRunning := false
	second := New(Deps{
		Config: cfg, Profile: profile, Tasks: tr, Store: st, SessionID: "ses_restart", Cwd: dir,
		StartQueue: func(ctx context.Context) error {
			if queueRunning {
				return domain.ErrAlreadyRunning
			}
			starts.Add(1)
			queueRunning = true
			return nil
		},
		QueueStatus: func() QueueState { return QueueState{Running: queueRunning} },
	})
	second.mu.Lock()
	second.run.Tasks = []domain.Task{{ID: task.ID, BoardID: task.ID, Status: domain.TaskPending, Complexity: 1, WorkerID: "coder"}}
	second.mu.Unlock()
	state := second.Reconcile(context.Background())
	if state.Action != "start" || state.Code != "restart" || !containsString(state.AllowedActions, "resume") {
		t.Fatalf("restart reconcile = %+v", state)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := second.Resume(ctx); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	if starts.Load() != 1 {
		t.Fatalf("restart started queue %d times", starts.Load())
	}
	if err := second.Pause(); err != nil {
		t.Fatal(err)
	}
}
