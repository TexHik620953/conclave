package board

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

type fakeClient struct{ calls int }

func (f *fakeClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	if f.calls == 1 {
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "w", Name: "write_file", Arguments: `{"path":"done.txt","content":"ok"}`}})
	} else {
		_ = sink(llm.Event{Type: llm.EventText, Text: "implemented"})
	}
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRunnerClaimsAndExecutesTask(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	run(t, dir, "config", "user.email", "a@b.c")
	run(t, dir, "config", "user.name", "a")
	run(t, dir, "config", "core.autocrlf", "false")
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("x"), 0o644)
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "init")
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Create(context.Background(), tracker.CreateInput{Title: "do", Description: "write file", Complexity: 1, Priority: 5, Status: tracker.StatusReady, CreatedBy: "user"}, "user"); err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {
		BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 10000, MaxOutput: 1000}},
	}}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	r := New(Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: event.New(), Cwd: dir, Client: func(ref string) (llm.Client, llm.Model, error) {
		return &fakeClient{}, llm.Model{Provider: "fake", ID: "m", Context: 10000}, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		tasks, _ := tr.List(context.Background(), tracker.Filter{})
		if len(tasks) == 1 && tasks[0].Status == tracker.StatusReview {
			if tasks[0].Branch == "" || tasks[0].Commit == "" {
				t.Fatalf("execution metadata = %#v", tasks[0])
			}
			attempts, _ := tr.Attempts(context.Background(), tasks[0].ID)
			if len(attempts) != 1 {
				t.Fatalf("attempts = %d", len(attempts))
			}
			entries, _ := tr.Logs(context.Background(), tasks[0].ID, attempts[0].ID)
			if len(entries) == 0 {
				t.Fatal("task logs are empty")
			}
			r.Pause()
			return
		}
		if len(tasks) == 1 && tasks[0].Status == tracker.StatusBlocked {
			t.Fatalf("task blocked: %s", tasks[0].Context)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("task did not reach review")
}

func run(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
}

type scriptedClient struct {
	calls []func(sink func(llm.Event) error)
	n     int
}

func (f *scriptedClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	i := f.n
	f.n++
	if i >= len(f.calls) {
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	} else {
		f.calls[i](sink)
	}
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2}})
	return sink(llm.Event{Type: llm.EventDone})
}

func toolCall(id, name, args string) func(sink func(llm.Event) error) {
	return func(sink func(llm.Event) error) {
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: id, Name: name, Arguments: args}})
	}
}

func finalText(text string) func(sink func(llm.Event) error) {
	return func(sink func(llm.Event) error) {
		_ = sink(llm.Event{Type: llm.EventText, Text: text})
	}
}

func setupRunnerRepo(t *testing.T) (string, *tracker.Service) {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "init", "-q")
	run(t, dir, "config", "user.email", "a@b.c")
	run(t, dir, "config", "user.name", "a")
	run(t, dir, "config", "core.autocrlf", "false")
	_ = os.WriteFile(filepath.Join(dir, "README.md"), []byte("original"), 0o644)
	run(t, dir, "add", ".")
	run(t, dir, "commit", "-qm", "init")
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	tr, err := tracker.New(st.DB(), dir)
	if err != nil {
		t.Fatal(err)
	}
	return dir, tr
}

func startRunnerTask(t *testing.T, dir string, tr *tracker.Service, profile config.Profile, client llm.Client, input tracker.CreateInput) tracker.Task {
	t.Helper()
	if input.Complexity == 0 {
		input.Complexity = 1
	}
	if input.Priority == 0 {
		input.Priority = 5
	}
	input.Status = tracker.StatusReady
	input.CreatedBy = "user"
	task, err := tr.Create(context.Background(), input, "user")
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config.Config{Providers: map[string]config.Provider{"fake": {
		BaseURL: "http://fake", Models: map[string]config.Model{"m": {Context: 10000, MaxOutput: 1000}},
	}}}
	r := New(Deps{Config: cfg, Profile: profile, Tracker: tr, Bus: event.New(), Cwd: dir, Client: func(ref string) (llm.Client, llm.Model, error) {
		return client, llm.Model{Provider: "fake", ID: "m", Context: 10000}, nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	if err := r.Start(ctx); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		got, err := tr.Get(context.Background(), task.ID)
		if err == nil && got.Status == tracker.StatusReview {
			r.Pause()
			return *got
		}
		if err == nil && got.Status == tracker.StatusBacklog && got.FailureReason != "" {
			t.Fatalf("task failed: %s", got.FailureReason)
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("task did not reach review")
	return tracker.Task{}
}

func TestRunnerReadOnlyVerifierCannotModifyFiles(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	baseOut, err := exec.Command("git", "-C", dir, "rev-parse", "HEAD").Output()
	if err != nil {
		t.Fatal(err)
	}
	base := string(baseOut)
	client := &scriptedClient{calls: []func(func(llm.Event) error){
		toolCall("v1", "shell", `{"command":"echo hacked > README.md"}`),
		finalText("verification complete"),
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "verifier", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "shell"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	task := startRunnerTask(t, dir, tr, profile, client, tracker.CreateInput{Title: "verify", Description: "verify"})
	if task.Commit != strings.TrimSpace(base) {
		t.Fatalf("read-only commit = %q, want base %q", task.Commit, strings.TrimSpace(base))
	}
	attempts, _ := tr.Attempts(context.Background(), task.ID)
	if len(attempts) == 0 {
		t.Fatal("missing attempts")
	}
	logs, _ := tr.Logs(context.Background(), task.ID, attempts[0].ID)
	foundReadOnlyError := false
	for _, entry := range logs {
		if strings.Contains(entry.Content, `unknown tool "shell"`) {
			foundReadOnlyError = true
		}
	}
	if !foundReadOnlyError {
		t.Fatalf("read-only shell violation was not logged: %#v", logs)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "README.md")); string(b) != "original" {
		t.Fatalf("source README changed: %q", b)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".conclave", "board", filepath.Base(dir), task.ID+"-a*"))
	if len(matches) == 0 {
		t.Fatal("missing board worktree")
	}
	if b, _ := os.ReadFile(filepath.Join(matches[0], "README.md")); string(b) != "original" {
		t.Fatalf("verifier worktree README changed: %q", b)
	}
	status, _ := exec.Command("git", "-C", matches[0], "status", "--porcelain").Output()
	if strings.TrimSpace(string(status)) != "" {
		t.Fatalf("verifier worktree is dirty: %q", status)
	}
}

func TestRunnerDiscardsOutOfScopeWriterChanges(t *testing.T) {
	dir, tr := setupRunnerRepo(t)
	client := &scriptedClient{calls: []func(func(llm.Event) error){
		toolCall("w1", "write_file", `{"path":"internal/report/report.go","content":"package report\n"}`),
		toolCall("w2", "shell", `{"command":"echo hacked > README.md && echo x > artifact.exe"}`),
		finalText("implemented"),
	}}
	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1, Tools: []string{"read_file", "write_file", "edit_file", "shell"}}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	task := startRunnerTask(t, dir, tr, profile, client, tracker.CreateInput{Title: "implement", Description: "implement", WriteScope: []string{"internal/report"}})
	if task.Branch == "" || task.Commit == "" {
		t.Fatalf("task metadata missing: %#v", task)
	}
	names, _ := exec.Command("git", "-C", dir, "show", "--name-only", "--format=", task.Commit).Output()
	if !strings.Contains(string(names), "internal/report/report.go") {
		t.Fatalf("in-scope file was not committed: %q", names)
	}
	if strings.Contains(string(names), "README.md") || strings.Contains(string(names), "artifact.exe") {
		t.Fatalf("out-of-scope file was committed: %q", names)
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".conclave", "board", filepath.Base(dir), task.ID+"-a*"))
	if len(matches) == 0 {
		t.Fatal("missing board worktree")
	}
	if b, _ := os.ReadFile(filepath.Join(matches[0], "README.md")); string(b) != "original" {
		t.Fatalf("worktree README was not restored: %q", b)
	}
	if _, err := os.Stat(filepath.Join(matches[0], "artifact.exe")); !os.IsNotExist(err) {
		t.Fatalf("out-of-scope artifact remains: %v", err)
	}
}
