package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tools"
)

type fakeClient struct {
	calls int
}

func (f *fakeClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	if f.calls == 1 {
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{
			ID: "c1", Name: "write_file", Arguments: `{"path":"hello.txt","content":"hello"}`,
		}})
	} else {
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	}
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 12, CompletionTokens: 2}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRuntimeRecordsRequestAndSafeToolMetrics(t *testing.T) {
	dir := t.TempDir()
	rt := New(Config{
		AgentID: "test", SessionID: "ses_metrics", RunID: "run_metrics", AttemptID: "att_metrics", Pool: "pool-1",
		ProfileName: "default", ProfileVersion: "pv-1", RetryReason: "attempt_failed",
		Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000}, Effort: "medium",
		Client: &fakeClient{}, System: "test", Cwd: dir, Mode: domain.ModeBuild, Tools: tools.Builtins(),
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "write"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Records) != 2 {
		t.Fatalf("records = %#v", res.Records)
	}
	rec := res.Records[0]
	if rec.RunID != "run_metrics" || rec.AttemptID != "att_metrics" || rec.Pool != "pool-1" || rec.Profile != "default" || rec.ProfileVersion != "pv-1" || rec.RequestID == "" || rec.Step != 0 || rec.Outcome != "ok" || rec.StartedAt.IsZero() || rec.DurationMS < 0 {
		t.Fatalf("request metrics = %#v", rec)
	}
	if rec.RetryReason != "attempt_failed" || rec.Effort == "" {
		t.Fatalf("request metadata = %#v", rec)
	}
	toolSpan := domain.MetricSpan{}
	found := false
	for _, sp := range res.Spans {
		if sp.Kind == "tool" && sp.Name == "write_file" {
			toolSpan, found = sp, true
		}
	}
	if !found {
		t.Fatalf("tool spans = %#v", res.Spans)
	}
	if toolSpan.DurationMS < 0 || toolSpan.SizeBefore == 0 || toolSpan.SizeAfter == 0 || len(toolSpan.ChangedPaths) != 1 || toolSpan.ChangedPaths[0] != "hello.txt" || toolSpan.Outcome != "ok" {
		t.Fatalf("tool span = %#v", toolSpan)
	}
}

func TestRuntimeExecutesToolLoop(t *testing.T) {
	dir := t.TempDir()
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: &fakeClient{}, System: "test", Cwd: dir, Mode: domain.ModeBuild,
		Tools: tools.Builtins(),
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "write"}})
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dir, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "hello" {
		t.Fatalf("file = %q", b)
	}
	if len(res.Messages) != 3 {
		t.Fatalf("messages = %d, want assistant/tool/assistant", len(res.Messages))
	}
	if len(res.Records) != 2 || res.Records[0].Provider != "fake" || res.Records[0].InputTokens != 12 {
		t.Fatalf("usage records = %#v", res.Records)
	}
}

type batchClient struct{ calls int }

func (f *batchClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	if f.calls == 1 {
		for _, id := range []string{"a", "b"} {
			_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: id, Name: "read_file", Arguments: `{"path":"x"}`}})
		}
	} else {
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	}
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 1, CompletionTokens: 1}})
	return sink(llm.Event{Type: llm.EventDone})
}

type slowRead struct {
	active int32
	max    int32
}

func (s *slowRead) Name() string   { return "read_file" }
func (s *slowRead) Spec() llm.Tool { return llm.Tool{Name: "read_file", Parameters: map[string]any{}} }
func (s *slowRead) Run(ctx context.Context, env tools.Env, args json.RawMessage) (string, error) {
	n := atomic.AddInt32(&s.active, 1)
	for {
		old := atomic.LoadInt32(&s.max)
		if n <= old || atomic.CompareAndSwapInt32(&s.max, old, n) {
			break
		}
	}
	time.Sleep(100 * time.Millisecond)
	atomic.AddInt32(&s.active, -1)
	return "ok", nil
}

func TestParallelReadOnlyToolBatch(t *testing.T) {
	tool := &slowRead{}
	reg := tools.NewRegistry()
	reg.Add(tool)
	rt := New(Config{AgentID: "x", Model: llm.Model{Ref: "f/m", ID: "m"}, Client: &batchClient{}, Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: reg})
	start := time.Now()
	_, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "go"}})
	if err != nil {
		t.Fatal(err)
	}
	if time.Since(start) > 180*time.Millisecond {
		t.Fatalf("tools were not parallel: %s", time.Since(start))
	}
	if atomic.LoadInt32(&tool.max) < 2 {
		t.Fatal("max concurrency was 1")
	}
}

func TestShellReadOnlyClassification(t *testing.T) {
	readOnly := []string{
		`{"command":"git log --oneline -5"}`,
		`{"command":"cd pkg && grep -n Auth . 2>/dev/null"}`,
		`{"command":"git show HEAD --stat | head -40"}`,
		`{"command":"find . -maxdepth 2 -name '*.go'"}`,
		`{"command":"sed -n '1,20p' README.md"}`,
	}
	for _, raw := range readOnly {
		if !shellReadOnly(raw) {
			t.Errorf("expected read-only: %s", raw)
		}
	}
	writes := []string{
		`{"command":"echo x > file"}`,
		`{"command":"sed -i 's/a/b/' file"}`,
		`{"command":"git commit -am x"}`,
		`{"command":"rm -rf dir"}`,
		`{"command":"find . -delete"}`,
		`{"command":"python3 -c 'open(\"x\",\"w\").write(\"x\")'"}`,
	}
	for _, raw := range writes {
		if shellReadOnly(raw) {
			t.Errorf("expected write/side effect: %s", raw)
		}
	}
}

type editFailTwiceClient struct{ calls int }

func (f *editFailTwiceClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	if f.calls <= 2 {
		args := fmt.Sprintf(`{"path":"a.txt","old_string":"actual content\nmissing %d","new_string":"x"}`, f.calls)
		_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: fmt.Sprintf("e%d", f.calls), Name: "edit_file", Arguments: args}})
	} else {
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	}
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRuntimeEditMismatchSuggestsAlternativeAfterSecondFailure(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("actual content\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: &editFailTwiceClient{}, System: "test", Cwd: dir, Mode: domain.ModeBuild, Tools: tools.Builtins(), MaxSteps: 5,
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "edit"}})
	if err != nil {
		t.Fatal(err)
	}
	var toolMsgs []domain.Message
	for _, m := range res.Messages {
		if m.Role == domain.RoleTool {
			toolMsgs = append(toolMsgs, m)
		}
	}
	if len(toolMsgs) != 2 {
		t.Fatalf("tool messages = %#v", toolMsgs)
	}
	if !strings.Contains(toolMsgs[0].Content, "version ") || !strings.Contains(toolMsgs[0].Content, "read_file offset=") {
		t.Fatalf("first diagnostic = %q", toolMsgs[0].Content)
	}
	if !strings.Contains(toolMsgs[1].Content, "do not retry the same old_string") || !strings.Contains(toolMsgs[1].Content, "write_file") {
		t.Fatalf("second diagnostic guidance = %q", toolMsgs[1].Content)
	}
}

func TestAskUserWaitsWithoutToolTimeout(t *testing.T) {
	if got := toolTimeout("ask_user"); got != 0 {
		t.Fatalf("ask_user timeout = %s, want 0 (waits for a human or run cancellation)", got)
	}
	if got := toolTimeout("read_file"); got <= 0 {
		t.Fatalf("read_file timeout = %s", got)
	}
}

func TestEmptyResponseIsRetried(t *testing.T) {
	dir := t.TempDir()
	client := &emptyThenTextClient{}
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: client, System: "test", Cwd: dir, Mode: domain.ModeBuild, Tools: tools.Builtins(), MaxSteps: 5,
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 2 || len(res.Messages) != 1 || res.Messages[0].Content != "done" {
		t.Fatalf("calls=%d messages=%#v", client.calls, res.Messages)
	}
}

type emptyThenTextClient struct{ calls int }

func (f *emptyThenTextClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	if f.calls == 2 {
		_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	}
	return sink(llm.Event{Type: llm.EventDone})
}

type repeatingListClient struct{ calls int }

func (f *repeatingListClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{
		ID: fmt.Sprintf("c%d", f.calls), Name: "list_dir", Arguments: `{"path":"."}`,
	}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRuntimeStopsRepeatedIdenticalCalls(t *testing.T) {
	client := &repeatingListClient{}
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: client, System: "test", Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: tools.Builtins(), MaxSteps: 10,
	})
	_, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "go"}})
	if err == nil || !strings.Contains(err.Error(), "no progress") {
		t.Fatalf("error = %v, want no progress", err)
	}
	if client.calls >= 10 {
		t.Fatalf("runtime burned all steps: calls=%d", client.calls)
	}
}

type scopeLoopClient struct{ calls int }

func (f *scopeLoopClient) Stream(ctx context.Context, m llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.calls++
	_ = sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{
		ID: fmt.Sprintf("s%d", f.calls), Name: "write_file",
		Arguments: fmt.Sprintf(`{"path":"outside.txt","content":"v%d"}`, f.calls),
	}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRuntimeStopsRepeatedScopeViolations(t *testing.T) {
	client := &scopeLoopClient{}
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000},
		Client: client, System: "test", Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: tools.Builtins(), MaxSteps: 20,
		Permissions: tools.Env{WriteScope: []string{"allowed.txt"}},
	})
	_, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "go"}})
	if err == nil || !strings.Contains(err.Error(), "write_scope") {
		t.Fatalf("error = %v, want write_scope violation", err)
	}
	if client.calls != 3 {
		t.Fatalf("calls = %d, want 3", client.calls)
	}
}
