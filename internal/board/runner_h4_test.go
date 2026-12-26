package board

import (
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/tracker"
)

func TestRunnerWakesOnBoardEventsAndHonoursDispatchHold(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	bus := event.New()
	tr.SetBus(bus)
	gated := &gatedClient{release: make(chan struct{})}
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {
		BaseURL: "http://fake", MaxParallel: 2, Models: map[string]config.Model{"m": {Context: 100000}},
	}}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 2, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 2},
	}
	r := New(Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: bus, Cwd: dir, Client: fakeFactory(gated)})
	release := r.HoldDispatch()
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "held", WriteScope: []string{"README.md"}})
	time.Sleep(200 * time.Millisecond)
	got, err := tr.Get(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != tracker.StatusReady || got.Attempts != 0 {
		t.Fatalf("dispatch hold was ignored: %+v", got)
	}
	release()
	// The release wakes the scheduler immediately; the fallback reconciliation
	// interval is 10 seconds, so pending/claimed is enough to prove Wake works.
	deadline := time.Now().Add(2 * time.Second)
	for {
		got, _ = tr.Get(t.Context(), task.ID)
		if got.Status == tracker.StatusClaimed || got.Status == tracker.StatusInProgress {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("release did not wake runner: %+v status=%+v", got, r.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	close(gated.release)
	waitTaskStatus(t, tr, task.ID, tracker.StatusReview)

	// A task created while the runner is idle wakes it through board.changed.
	next := createFeatureTask(t, tr, tracker.CreateInput{Title: "event wake", WriteScope: []string{"README.md"}})
	deadline = time.Now().Add(2 * time.Second)
	for {
		got, _ = tr.Get(t.Context(), next.ID)
		if got.Status == tracker.StatusClaimed || got.Status == tracker.StatusInProgress || got.Status == tracker.StatusReview {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("board.changed did not wake runner: %+v status=%+v", got, r.Status())
		}
		time.Sleep(20 * time.Millisecond)
	}
	r.Pause()
}
