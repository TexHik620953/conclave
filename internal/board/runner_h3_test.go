package board

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tracker"
)

func TestRunnerBlocksUnchangedVerificationRetry(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		if call == 1 {
			emitTool(sink, "w1", "write_file", `{"path":"broken.flag","content":"x"}`)
		} else {
			_ = sink(llm.Event{Type: llm.EventText, Text: fmt.Sprintf("attempt %d", call)})
		}
		return nil
	}}
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test ! -e broken.flag"}}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, cfg, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "unchanged verify", Description: "verify", WriteScope: []string{"broken.flag"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusBlocked, tracker.StatusReview, tracker.StatusBacklog)
	if got.Status != tracker.StatusBlocked {
		t.Fatalf("status = %s failure=%s", got.Status, got.FailureReason)
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) != 2 {
		t.Fatalf("unchanged verification should stop after 2 attempts, got %d", len(attempts))
	}
	comments, _ := tr.Comments(context.Background(), task.ID)
	found := false
	for _, c := range comments {
		if strings.Contains(c.Body, "verification failed again without new changes") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing unchanged verification explanation: %#v", comments)
	}
}

func TestRunnerDoesNotRestartWorkerForTransientProviderFailure(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		return fmt.Errorf("provider HTTP 429: busy")
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, &config.Config{}, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "transient", Description: "transient", WriteScope: []string{"README.md"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusBlocked, tracker.StatusReview, tracker.StatusBacklog)
	if got.Status != tracker.StatusBlocked {
		t.Fatalf("status = %s failure=%s", got.Status, got.FailureReason)
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) != 1 {
		t.Fatalf("transient provider failure restarted worker: attempts = %d", len(attempts))
	}
}
