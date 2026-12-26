package board

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tracker"
)

type gatedClient struct {
	mu      sync.Mutex
	active  int
	max     int
	started int
	release chan struct{}
}

func (c *gatedClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	c.mu.Lock()
	c.active++
	c.started++
	if c.active > c.max {
		c.max = c.active
	}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.active--
		c.mu.Unlock()
	}()
	select {
	case <-c.release:
	case <-ctx.Done():
		return ctx.Err()
	}
	_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	return sink(llm.Event{Type: llm.EventDone})
}

func (c *gatedClient) counts() (started, max int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.started, c.max
}

func TestRunnerReservesProviderSlotForAttemptModel(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &gatedClient{release: make(chan struct{})}
	var factoryCalls []string
	var mu sync.Mutex
	cfg := &config.Config{Providers: map[string]config.Provider{
		"primary": {BaseURL: "http://primary", MaxParallel: 1, Models: map[string]config.Model{"m": {Context: 100000}}},
		"retry":   {BaseURL: "http://retry", MaxParallel: 1, Models: map[string]config.Model{"strong": {Context: 100000}}},
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{
			ID: "coder", Model: "primary/m", RetryModel: "retry/strong",
			Complexity: []int{1}, Instances: 2, Tools: []string{"read_file", "write_file"},
		}},
		Limits: config.Limits{MaxParallel: 2},
	}
	factory := func(ref string) (llm.Client, llm.Model, error) {
		mu.Lock()
		factoryCalls = append(factoryCalls, ref)
		mu.Unlock()
		switch ref {
		case "primary/m", "retry/strong":
			parts := strings.SplitN(ref, "/", 2)
			return client, llm.Model{Ref: ref, Provider: parts[0], ID: parts[1], Context: 100000}, nil
		default:
			return nil, llm.Model{}, fmt.Errorf("model %q is not configured", ref)
		}
	}
	ids := make([]string, 0, 2)
	for i := 0; i < 2; i++ {
		task := createFeatureTask(t, tr, tracker.CreateInput{Title: fmt.Sprintf("retry-%d", i), WriteScope: []string{"README.md"}})
		claimed, err := tr.ClaimNextIn(t.Context(), tracker.ProjectScope, "coder", []tracker.WorkerSlot{{ID: "coder", Complexities: []int{1}}}, time.Minute)
		if err != nil || claimed == nil || claimed.ID != task.ID {
			t.Fatalf("seed claim: %#v %v", claimed, err)
		}
		if _, err := tr.Transition(t.Context(), claimed.ID, tracker.StatusReady, "test"); err != nil {
			t.Fatal(err)
		}
		if _, err := tr.Transition(t.Context(), claimed.ID, tracker.StatusBacklog, "test"); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, task.ID)
	}
	for _, id := range ids {
		if _, err := tr.Transition(t.Context(), id, tracker.StatusReady, "test"); err != nil {
			t.Fatal(err)
		}
	}
	r := New(Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: event.New(), Cwd: dir, Client: factory})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		started, _ := client.counts()
		if started == 1 {
			break
		}
		if time.Now().After(deadline) {
			tasks, _ := tr.List(context.Background(), tracker.Filter{})
			t.Fatalf("first retry attempt did not start: status=%+v tasks=%+v", r.Status(), tasks)
		}
		time.Sleep(20 * time.Millisecond)
	}
	// Wait for the dispatcher to observe the saturated retry provider.
	waitingDeadline := time.Now().Add(5 * time.Second)
	for {
		st := r.Status()
		if strings.Contains(st.Waiting, "retry") && st.Providers["retry"] == 1 {
			break
		}
		if time.Now().After(waitingDeadline) {
			t.Fatalf("provider saturation not visible: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if started, max := client.counts(); started != 1 || max != 1 {
		t.Fatalf("provider limit exceeded before release: started=%d max=%d", started, max)
	}
	close(client.release)
	for _, id := range ids {
		waitTaskStatus(t, tr, id, tracker.StatusReview)
	}
	if started, max := client.counts(); started != 2 || max != 1 {
		t.Fatalf("expected two sequential retry attempts: started=%d max=%d", started, max)
	}
	mu.Lock()
	calls := append([]string(nil), factoryCalls...)
	mu.Unlock()
	foundRetry := false
	for _, ref := range calls {
		if ref == "primary/m" {
			t.Fatalf("retry attempt unexpectedly resolved primary model: %v", calls)
		}
		if ref == "retry/strong" {
			foundRetry = true
		}
	}
	if !foundRetry {
		t.Fatalf("retry model was not resolved: %v", calls)
	}
}

func TestRunnerMissingModelDoesNotConsumeAttempt(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {BaseURL: "http://fake", MaxParallel: 2, Models: map[string]config.Model{"m": {Context: 100000}}}}}
	profile := config.Profile{Workers: []config.WorkerConfig{{ID: "coder", Model: "missing/model", Complexity: []int{1}, Instances: 1}}}
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "missing", WriteScope: []string{"README.md"}})
	r := New(Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: event.New(), Cwd: dir, Client: func(ref string) (llm.Client, llm.Model, error) {
		return nil, llm.Model{}, fmt.Errorf("model %q is not configured", ref)
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		st := r.Status()
		if strings.Contains(st.Waiting, `model "missing/model" unavailable`) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("missing model not visible in queue status: %+v", st)
		}
		time.Sleep(20 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	got, err := tr.Get(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != tracker.StatusReady || got.Attempts != 0 {
		t.Fatalf("missing model consumed attempt: %+v", got)
	}
	r.Pause()
}

func TestStartIsAlreadyRunningSentinel(t *testing.T) {
	r := New(Deps{Cwd: t.TempDir()})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r.deps.Tracker = nil
	// Start needs a tracker only for persisted flags; use a minimal runner field.
	r.mu.Lock()
	r.run = true
	r.mu.Unlock()
	err := r.Start(ctx)
	if err == nil || !strings.Contains(err.Error(), domain.ErrAlreadyRunning.Error()) {
		t.Fatalf("Start on running queue = %v", err)
	}
}
