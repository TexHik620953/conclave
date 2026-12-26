package board

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

type funcClient struct {
	mu      sync.Mutex
	calls   int
	models  []string
	efforts []string
	msgs    [][]domain.Message
	fn      func(call int, req llm.Request, sink func(llm.Event) error) error
}

func (f *funcClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.models = append(f.models, m.Ref)
	f.efforts = append(f.efforts, req.Effort)
	f.msgs = append(f.msgs, append([]domain.Message(nil), req.Messages...))
	f.mu.Unlock()
	err := f.fn(call, req, sink)
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2}})
	_ = sink(llm.Event{Type: llm.EventDone})
	return err
}

func emitTool(sink func(llm.Event) error, id, name, args string) {
	_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: id, Name: name, Arguments: args}})
}

func setupFeatureRunner(t *testing.T, dir string, tr *tracker.Service, cfg *config.Config, profile config.Profile, factory ClientFactory) *Runner {
	t.Helper()
	if cfg.Providers == nil {
		cfg.Providers = map[string]config.Provider{}
	}
	cfg.Providers["fake"] = config.Provider{BaseURL: "http://fake", Models: map[string]config.Model{
		"m":      {Context: 100000, MaxOutput: 8000},
		"strong": {Context: 100000, MaxOutput: 8000},
	}}
	r := New(Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: event.New(), Cwd: dir, Client: factory})
	// A terminal task status may be visible before the final queue wakeup.
	// t.Context is cancelled before cleanup; drain readers before closing SQLite.
	t.Cleanup(r.background.Wait)
	if err := r.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	return r
}

func createFeatureTask(t *testing.T, tr *tracker.Service, input tracker.CreateInput) tracker.Task {
	t.Helper()
	if input.Complexity == 0 {
		input.Complexity = 1
	}
	if input.Priority == 0 {
		input.Priority = 5
	}
	if input.Status == "" {
		input.Status = tracker.StatusReady
	}
	if input.CreatedBy == "" {
		input.CreatedBy = "user"
	}
	task, err := tr.Create(context.Background(), input, "user")
	if err != nil {
		t.Fatal(err)
	}
	return *task
}

func waitTaskStatus(t *testing.T, tr *tracker.Service, id string, want ...tracker.TaskStatus) tracker.Task {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		got, err := tr.Get(context.Background(), id)
		if err == nil {
			for _, status := range want {
				if got.Status == status {
					return *got
				}
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, _ := tr.Get(context.Background(), id)
	t.Fatalf("task status = %v, want %v (%#v)", got.Status, want, got)
	return tracker.Task{}
}

func fakeFactory(client llm.Client) ClientFactory {
	return func(ref string) (llm.Client, llm.Model, error) {
		id := ref
		if i := strings.IndexByte(ref, '/'); i >= 0 {
			id = ref[i+1:]
		}
		return client, llm.Model{Ref: ref, Provider: "fake", ID: id, Context: 100000}, nil
	}
}

func TestRunnerVerificationGateRetriesWithFeedbackAndKeepsCheckpoint(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		switch call {
		case 1:
			emitTool(sink, "w1", "write_file", `{"path":"broken.flag","content":"x"}`)
		case 2:
			_ = sink(llm.Event{Type: llm.EventText, Text: "implemented"})
		case 3:
			emitTool(sink, "w2", "shell", `{"command":"rm -f broken.flag"}`)
		case 4:
			_ = sink(llm.Event{Type: llm.EventText, Text: "fixed"})
		}
		return nil
	}}
	cfg := &config.Config{Verification: config.VerificationConfig{Commands: []string{"test ! -e broken.flag"}}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file", "shell"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, cfg, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "verify", Description: "verify", WriteScope: []string{"broken.flag", "README.md"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusReview, tracker.StatusBlocked, tracker.StatusBacklog)
	if got.Status != tracker.StatusReview {
		t.Fatalf("task status = %s failure=%s", got.Status, got.FailureReason)
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	if got.VerifyStatus != "passed" || !strings.Contains(got.VerifyOutput, "verification: passed") {
		t.Fatalf("verification = %q %q", got.VerifyStatus, got.VerifyOutput)
	}
	// Checkpoint is kept through review so a rejection can resume the history.
	checkpoint := filepath.Join(dir, ".conclave", "board", filepath.Base(dir), task.ID+".resume.json")
	if _, err := os.Stat(checkpoint); err != nil {
		t.Fatalf("checkpoint should exist while task is in review: %v", err)
	}
}

func TestRunnerScopeViolationBlocksAfterGuidanceRetry(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		emitTool(sink, fmt.Sprintf("w%d", call), "write_file", fmt.Sprintf(`{"path":"outside.txt","content":"v%d"}`, call))
		return nil
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, &config.Config{}, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "scope", Description: "scope", WriteScope: []string{"allowed.txt"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusBlocked, tracker.StatusBacklog, tracker.StatusReview)
	if got.Status != tracker.StatusBlocked {
		t.Fatalf("task status = %s failure=%s", got.Status, got.FailureReason)
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) != 2 {
		t.Fatalf("scope violation should retry exactly once with guidance: attempts = %d", len(attempts))
	}
	comments, _ := tr.Comments(context.Background(), task.ID)
	found := false
	for _, c := range comments {
		if strings.Contains(c.Body, "write_scope/read-only restriction") {
			found = true
		}
	}
	if !found {
		t.Fatalf("scope blocker comment missing: %#v", comments)
	}
}

func TestRunnerScopeViolationGuidanceAllowsRecovery(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	var sawGuidance bool
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		if call <= 3 {
			emitTool(sink, fmt.Sprintf("bad%d", call), "write_file", fmt.Sprintf(`{"path":"outside.txt","content":"v%d"}`, call))
			return nil
		}
		if call == 4 {
			sawGuidance = strings.Contains(req.Messages[len(req.Messages)-1].Content, "Stay within write_scope") ||
				strings.Contains(req.Messages[len(req.Messages)-2].Content, "Stay within write_scope")
			emitTool(sink, "w1", "write_file", `{"path":"allowed.txt","content":"ok"}`)
			return nil
		}
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
		return nil
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, &config.Config{}, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "scope recover", Description: "scope", WriteScope: []string{"allowed.txt"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusReview, tracker.StatusBlocked, tracker.StatusBacklog)
	if got.Status != tracker.StatusReview {
		t.Fatalf("task status = %s failure=%s", got.Status, got.FailureReason)
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d, want 2", len(attempts))
	}
	if !sawGuidance {
		t.Fatal("retry did not include write_scope guidance in checkpoint history")
	}
}

func TestRunnerEscalatesRetryModelAndEffort(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		if call == 1 {
			return errors.New("temporary provider failure")
		}
		if call == 2 {
			emitTool(sink, "w1", "write_file", `{"path":"hello.txt","content":"hello"}`)
			return nil
		}
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
		return nil
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Effort: "low", RetryModel: "fake/strong", RetryEffort: "high", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, &config.Config{}, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "escalate", Description: "escalate", WriteScope: []string{"hello.txt"}})
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusReview, tracker.StatusBlocked, tracker.StatusBacklog)
	if got.Status != tracker.StatusReview {
		t.Fatalf("task status = %s failure=%s", got.Status, got.FailureReason)
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) != 2 {
		t.Fatalf("attempts = %d", len(attempts))
	}
	if attempts[0].Model != "fake/m" || attempts[1].Model != "fake/strong" {
		t.Fatalf("attempt models = %q, %q", attempts[0].Model, attempts[1].Model)
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.models) < 3 || client.models[0] != "fake/m" || client.models[1] != "fake/strong" || client.models[2] != "fake/strong" {
		t.Fatalf("client models = %v", client.models)
	}
	if len(client.efforts) < 3 || client.efforts[0] != "low" || client.efforts[1] != "high" {
		t.Fatalf("client efforts = %v", client.efforts)
	}
}

func TestRunnerRejectionResumesCheckpointHistory(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &funcClient{fn: func(call int, req llm.Request, sink func(llm.Event) error) error {
		switch call {
		case 1:
			emitTool(sink, "w1", "write_file", `{"path":"hello.txt","content":"hello"}`)
		case 2:
			_ = sink(llm.Event{Type: llm.EventText, Text: "first result"})
		case 3:
			_ = sink(llm.Event{Type: llm.EventText, Text: "second result"})
		}
		return nil
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, &config.Config{}, profile, fakeFactory(client))
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "resume", Description: "resume", WriteScope: []string{"hello.txt"}})
	waitTaskStatus(t, tr, task.ID, tracker.StatusReview)
	if _, err := tr.Transition(context.Background(), task.ID, tracker.StatusReady, "reviewer"); err != nil {
		t.Fatal(err)
	}
	waitTaskStatus(t, tr, task.ID, tracker.StatusReview)
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.msgs) < 3 {
		t.Fatalf("calls = %d", len(client.msgs))
	}
	// Attempt 2 first request must include the checkpoint transcript, not only
	// the bootstrap user message.
	if len(client.msgs[2]) < 4 {
		t.Fatalf("resumed attempt lost history: %d messages", len(client.msgs[2]))
	}
	foundTool := false
	for _, m := range client.msgs[2] {
		if m.Role == domain.RoleTool && strings.Contains(m.Content, "wrote") {
			foundTool = true
		}
	}
	if !foundTool {
		t.Fatalf("resumed attempt missing previous tool result: %#v", client.msgs[2])
	}
}

func TestCompactCheckpointHistoryFitsBudget(t *testing.T) {
	msgs := []domain.Message{{Role: domain.RoleUser, Content: "initial task"}}
	for i := 0; i < 40; i++ {
		msgs = append(msgs,
			domain.Message{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: fmt.Sprintf("c%d", i), Name: "read_file", Arguments: `{"path":"x"}`}}},
			domain.Message{Role: domain.RoleTool, ToolCallID: fmt.Sprintf("c%d", i), Content: strings.Repeat("x", 5000)},
		)
	}
	msgs = append(msgs, domain.Message{Role: domain.RoleUser, Content: "latest guidance"})
	out := compactCheckpointHistory(msgs, 2000)
	if len(out) >= len(msgs) {
		t.Fatalf("history was not compacted: %d -> %d", len(msgs), len(out))
	}
	if out[0].Content != "initial task" || out[len(out)-1].Content != "latest guidance" {
		t.Fatalf("boundaries lost: %#v", out)
	}
	if historyChars(out) > 2000*3*40/100+6000 {
		t.Fatalf("compacted history still too large: %d chars", historyChars(out))
	}
	for i, m := range out {
		if i > 0 && m.Role == domain.RoleTool && (i == 0 || out[i-1].Role != domain.RoleAssistant) {
			t.Fatalf("orphan tool message at %d: %#v", i, out)
		}
		for _, tc := range m.ToolCalls {
			if !json.Valid([]byte(tc.Arguments)) {
				t.Fatalf("compaction produced invalid tool arguments: %q", tc.Arguments)
			}
		}
	}
	// Oversized tool-call arguments must be replaced by valid JSON, not truncated.
	big := []domain.Message{
		{Role: domain.RoleUser, Content: "initial task"},
		{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"x","content":"` + strings.Repeat("a", 9000) + `"}`}}},
		{Role: domain.RoleTool, ToolCallID: "w1", Content: strings.Repeat("r", 9000)},
		{Role: domain.RoleUser, Content: "latest"},
	}
	compacted := compactCheckpointHistory(big, 500)
	for _, m := range compacted {
		for _, tc := range m.ToolCalls {
			if !json.Valid([]byte(tc.Arguments)) {
				t.Fatalf("compacted tool arguments invalid: %q", tc.Arguments)
			}
		}
	}
}
