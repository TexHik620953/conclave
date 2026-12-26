package app

import (
	"context"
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
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/questions"
)

type fakeClient struct {
	mu     sync.Mutex
	calls  int
	handle func(ctx context.Context, call int, req llm.Request, sink func(llm.Event) error) error
}

func (f *fakeClient) Stream(ctx context.Context, _ llm.Model, req llm.Request, sink func(llm.Event) error) error {
	f.mu.Lock()
	f.calls++
	call := f.calls
	f.mu.Unlock()
	return f.handle(ctx, call, req, sink)
}

func (f *fakeClient) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

func textReply(text string) *fakeClient {
	return &fakeClient{handle: func(_ context.Context, call int, _ llm.Request, sink func(llm.Event) error) error {
		if err := sink(llm.Event{Type: llm.EventText, Text: fmt.Sprintf("%s-%d", text, call)}); err != nil {
			return err
		}
		if err := sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{Requests: 1, PromptTokens: 12, CompletionTokens: 3}}); err != nil {
			return err
		}
		return sink(llm.Event{Type: llm.EventDone})
	}}
}

func newChatTestApp(t *testing.T, client llm.Client) *App {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	global := config.GlobalPath()
	if err := os.MkdirAll(filepath.Dir(global), 0o755); err != nil {
		t.Fatal(err)
	}
	const yaml = `version: 1
default_profile: default
providers:
  fake:
    base_url: http://127.0.0.1:1/v1
    models:
      model:
        context: 8192
        max_output: 1024
        capabilities: {tools: true, reasoning: false, effort: true}
      model2:
        context: 4096
        max_output: 512
        capabilities: {tools: false, reasoning: false, effort: false}
profiles:
  default:
    agent:
      model: fake/model
      effort: medium
    master:
      model: fake/model
      effort: high
    workers: []
    limits:
      max_parallel: 2
      max_iterations: 2
  alt:
    agent:
      model: fake/model2
      effort: ultra
    master:
      model: fake/model
      effort: high
    workers: []
    limits:
      max_parallel: 1
      max_iterations: 1
`
	if err := os.WriteFile(global, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	a, err := New(context.Background(), t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })
	a.mu.Lock()
	a.clients = map[string]llm.Client{"fake": client}
	a.mu.Unlock()
	return a
}

func TestChatSendPersistsMessageAndTitle(t *testing.T) {
	ctx := context.Background()
	a := newChatTestApp(t, textReply("answer"))
	if err := a.Send(ctx, "  hello chat  "); err != nil {
		t.Fatal(err)
	}
	if a.session.Title != "hello chat" {
		t.Fatalf("title = %q", a.session.Title)
	}
	saved, err := a.store.LoadSession(ctx, a.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Messages) != 2 || saved.Messages[0].Role != domain.RoleUser || saved.Messages[0].Content != "hello chat" ||
		saved.Messages[1].Role != domain.RoleAssistant || saved.Messages[1].Content != "answer-1" {
		t.Fatalf("saved messages = %+v", saved.Messages)
	}
	if saved.UpdatedAt.IsZero() || saved.Cancelled || saved.Truncated {
		t.Fatalf("saved session flags = %+v", saved)
	}
	if err := a.Send(ctx, "   "); err != nil {
		t.Fatal(err)
	}
	if len(a.session.Messages) != 2 {
		t.Fatalf("blank send changed history: %d messages", len(a.session.Messages))
	}
	if err := a.SetEffort("extreme"); err == nil {
		t.Fatal("invalid effort accepted")
	}
	if err := a.SetModel("missing/model"); err == nil {
		t.Fatal("unknown model accepted")
	}
}

func TestChatRevertRegenerateFork(t *testing.T) {
	ctx := context.Background()
	client := textReply("answer")
	a := newChatTestApp(t, client)
	if err := a.Send(ctx, "first"); err != nil {
		t.Fatal(err)
	}
	if err := a.Send(ctx, "second"); err != nil {
		t.Fatal(err)
	}
	if len(a.session.Messages) != 4 {
		t.Fatalf("messages = %d", len(a.session.Messages))
	}
	// Keep first exchange and the second prompt, dropping only its answer.
	if err := a.Revert(ctx, 3); err != nil {
		t.Fatal(err)
	}
	if len(a.session.Messages) != 3 || a.session.Messages[2].Content != "second" || !a.session.Truncated {
		t.Fatalf("reverted session = %+v", a.session)
	}
	saved, err := a.store.LoadSession(ctx, a.session.ID)
	if err != nil || len(saved.Messages) != 3 || !saved.Truncated {
		t.Fatalf("persisted revert = %+v, %v", saved, err)
	}
	if err := a.RegenerateAt(ctx, -1); err != nil {
		t.Fatal(err)
	}
	if len(a.session.Messages) != 4 || a.session.Messages[3].Content != "answer-3" || a.session.Truncated {
		t.Fatalf("regenerated session = %+v", a.session)
	}
	if client.count() != 3 {
		t.Fatalf("model calls = %d, want 3", client.count())
	}
	oldID := a.session.ID
	oldTitle := a.session.Title
	if err := a.Fork(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if a.session.ID == oldID || a.session.Title != "Fork · "+oldTitle || len(a.session.Messages) != 2 || !a.session.Truncated {
		t.Fatalf("fork = %+v", a.session)
	}
	old, err := a.store.LoadSession(ctx, oldID)
	if err != nil || len(old.Messages) != 4 {
		t.Fatalf("original session changed by fork: %+v, %v", old, err)
	}
	persistedFork, err := a.store.LoadSession(ctx, a.session.ID)
	if err != nil || len(persistedFork.Messages) != 2 || persistedFork.Model != old.Model {
		t.Fatalf("persisted fork = %+v, %v", persistedFork, err)
	}
}

func TestRevertFirstPromptReturnsUnsavedDraft(t *testing.T) {
	ctx := context.Background()
	a := newChatTestApp(t, textReply("answer"))
	if err := a.Send(ctx, "only prompt"); err != nil {
		t.Fatal(err)
	}
	if sessions, _ := a.Sessions(ctx); len(sessions) != 1 {
		t.Fatalf("sessions before revert = %+v", sessions)
	}
	if err := a.Revert(ctx, 0); err != nil {
		t.Fatal(err)
	}
	if len(a.session.Messages) != 0 || a.session.Title != "New session" || a.session.Truncated || a.session.Cancelled ||
		a.session.ContextTokens != 0 || a.session.Usage.Requests != 0 {
		t.Fatalf("session after reverting first prompt = %+v", a.session)
	}
	if sessions, _ := a.Sessions(ctx); len(sessions) != 0 {
		t.Fatalf("reverted empty chat stayed in history: %+v", sessions)
	}
	if _, err := a.store.LoadSession(ctx, a.session.ID); err == nil {
		t.Fatal("reverted empty chat is still persisted")
	}
}

func TestChatCancelMarksSessionAndStaysPersisted(t *testing.T) {
	started := make(chan struct{})
	client := &fakeClient{handle: func(ctx context.Context, _ int, _ llm.Request, _ func(llm.Event) error) error {
		close(started)
		<-ctx.Done()
		return ctx.Err()
	}}
	a := newChatTestApp(t, client)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Send(ctx, "stop me") }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("model was not called")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("send error = %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("send did not stop")
	}
	if !a.session.Cancelled || a.session.Truncated {
		t.Fatalf("cancelled flags = %+v", a.session)
	}
	saved, err := a.store.LoadSession(context.Background(), a.session.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.Cancelled || len(saved.Messages) != 1 || saved.Messages[0].Content != "stop me" {
		t.Fatalf("saved cancelled session = %+v", saved)
	}
	if a.State().Busy {
		t.Fatal("app stayed busy after cancel")
	}
}

func TestChatAskUserInteractiveFlow(t *testing.T) {
	ctx := context.Background()
	var mu sync.Mutex
	var second llm.Request
	args := `{"title":"Pick fruit","category":"clarification","questions":[{"id":"q1","text":"Fruit?","type":"single","required":true,"options":[{"id":"a","label":"Apple"},{"id":"b","label":"Banana"}]}]}`
	client := &fakeClient{handle: func(_ context.Context, call int, req llm.Request, sink func(llm.Event) error) error {
		if call == 1 {
			if err := sink(llm.Event{Type: llm.EventTool, ToolCall: domain.ToolCall{ID: "call_1", Name: "ask_user", Arguments: args}}); err != nil {
				return err
			}
			return sink(llm.Event{Type: llm.EventDone})
		}
		mu.Lock()
		second = req
		mu.Unlock()
		if err := sink(llm.Event{Type: llm.EventText, Text: "chosen apple"}); err != nil {
			return err
		}
		return sink(llm.Event{Type: llm.EventDone})
	}}
	a := newChatTestApp(t, client)
	a.mu.Lock()
	sid := a.session.ID
	a.mu.Unlock()
	done := make(chan error, 1)
	go func() { done <- a.Send(ctx, "ask me") }()
	var set *questions.Set
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		set, _ = a.Questions().PendingForSession(ctx, sid)
		if set != nil {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("send returned before the question was answered: %v", err)
		default:
		}
		time.Sleep(10 * time.Millisecond)
	}
	if set == nil || set.Title != "Pick fruit" || len(set.Questions) != 1 || set.Questions[0].Text != "Fruit?" {
		t.Fatalf("pending question = %+v", set)
	}
	if board, _ := a.Questions().ListAutonomous(ctx, ""); len(board) != 0 {
		t.Fatalf("interactive question leaked to Questions board: %+v", board)
	}
	if n, _ := a.Questions().Count(ctx); n != 0 {
		t.Fatalf("interactive question count = %d", n)
	}
	if _, err := a.Questions().Answer(ctx, set.ID, map[string]questions.Question{
		"q1": {ID: "q1", Selected: []string{"a"}},
	}, "human"); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("agent did not continue after answer")
	}
	mu.Lock()
	req := second
	mu.Unlock()
	if len(req.Messages) < 2 || req.Messages[len(req.Messages)-1].Role != domain.RoleTool {
		t.Fatalf("second request messages = %+v", req.Messages)
	}
	toolResult := req.Messages[len(req.Messages)-1].Content
	if !strings.Contains(toolResult, `"text":"Fruit?"`) || !strings.Contains(toolResult, `"selected":["a"]`) ||
		!strings.Contains(toolResult, `"label":"Apple"`) {
		t.Fatalf("tool result = %s", toolResult)
	}
	if a.session.Messages[len(a.session.Messages)-1].Content != "chosen apple" {
		t.Fatalf("final messages = %+v", a.session.Messages)
	}
	if pending, _ := a.Questions().PendingForSession(ctx, sid); pending != nil {
		t.Fatalf("answered question still pending: %+v", pending)
	}
	if all, _ := a.Questions().List(ctx, ""); len(all) != 0 {
		t.Fatalf("interactive question was not cleaned up: %+v", all)
	}
}

func TestChatCompactReplacesHistoryWithSummary(t *testing.T) {
	ctx := context.Background()
	client := &fakeClient{handle: func(_ context.Context, _ int, _ llm.Request, sink func(llm.Event) error) error {
		if err := sink(llm.Event{Type: llm.EventText, Text: "summary body"}); err != nil {
			return err
		}
		if err := sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{Requests: 1, PromptTokens: 900, CompletionTokens: 18}}); err != nil {
			return err
		}
		return sink(llm.Event{Type: llm.EventDone})
	}}
	a := newChatTestApp(t, client)
	now := time.Now()
	a.mu.Lock()
	a.session.Title = "compact me"
	a.session.Messages = []domain.Message{
		{ID: "m1", Role: domain.RoleUser, Content: "one", CreatedAt: now},
		{ID: "m2", Role: domain.RoleAssistant, Content: "two", CreatedAt: now},
		{ID: "m3", Role: domain.RoleUser, Content: "three", CreatedAt: now},
		{ID: "m4", Role: domain.RoleAssistant, Content: "four", CreatedAt: now},
	}
	a.mu.Unlock()
	if err := a.store.SaveSession(ctx, a.session); err != nil {
		t.Fatal(err)
	}
	if err := a.Compact(ctx); err != nil {
		t.Fatal(err)
	}
	if len(a.session.Messages) != 1 || !strings.Contains(a.session.Messages[0].Content, "summary body") {
		t.Fatalf("compacted messages = %+v", a.session.Messages)
	}
	wantTokens := len([]rune(a.session.Messages[0].Content)) / 4
	if wantTokens < 1 {
		wantTokens = 1
	}
	if a.session.ContextTokens != wantTokens {
		t.Fatalf("context tokens after compact = %d, want estimated summary size %d", a.session.ContextTokens, wantTokens)
	}
	saved, err := a.store.LoadSession(ctx, a.session.ID)
	if err != nil || len(saved.Messages) != 1 || saved.ContextTokens != wantTokens {
		t.Fatalf("persisted compact = %+v, %v", saved, err)
	}
	a.mu.Lock()
	a.session.Messages = a.session.Messages[:1]
	a.mu.Unlock()
	if err := a.Compact(ctx); err == nil {
		t.Fatal("compact accepted a short session")
	}
}

func TestSwitchProfileResetsChatModelAndEffort(t *testing.T) {
	ctx := context.Background()
	a := newChatTestApp(t, textReply("answer"))
	if err := a.Send(ctx, "hello"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetProfile("missing"); err == nil {
		t.Fatal("unknown profile accepted")
	}
	if err := a.SetProfile("alt"); err != nil {
		t.Fatal(err)
	}
	if a.session.Model != "fake/model2" || a.session.Effort != "ultra" || a.ProfileName() != "alt" {
		t.Fatalf("session/profile after switch = %+v / %q", a.session, a.ProfileName())
	}
	saved, err := a.store.LoadSession(ctx, a.session.ID)
	if err != nil || saved.Model != "fake/model2" || saved.Effort != "ultra" {
		t.Fatalf("persisted profile switch = %+v, %v", saved, err)
	}
}

func TestSessionRenameOpenDeleteLifecycle(t *testing.T) {
	ctx := context.Background()
	a := newChatTestApp(t, textReply("answer"))
	if err := a.Send(ctx, "one"); err != nil {
		t.Fatal(err)
	}
	firstID := a.session.ID
	if err := a.SetEffort("high"); err != nil {
		t.Fatal(err)
	}
	if err := a.SetPlanOnly(true); err != nil {
		t.Fatal(err)
	}
	if err := a.NewConversation(); err != nil {
		t.Fatal(err)
	}
	secondID := a.session.ID
	if secondID == firstID {
		t.Fatal("new conversation reused a non-empty session")
	}
	if err := a.Send(ctx, "two"); err != nil {
		t.Fatal(err)
	}
	before, err := a.store.LoadSession(ctx, firstID)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.RenameSession(ctx, firstID, "Renamed chat"); err != nil {
		t.Fatal(err)
	}
	renamed, err := a.store.LoadSession(ctx, firstID)
	if err != nil {
		t.Fatal(err)
	}
	if renamed.Title != "Renamed chat" || !renamed.UpdatedAt.Equal(before.UpdatedAt) {
		t.Fatalf("rename changed title/updated_at: %+v -> %+v", before, renamed)
	}
	if err := a.RenameSession(ctx, firstID, "   "); err == nil {
		t.Fatal("empty rename accepted")
	}
	if err := a.OpenSession(ctx, "ses_missing"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("missing session error = %v", err)
	}
	if err := a.OpenSession(ctx, firstID); err != nil {
		t.Fatal(err)
	}
	if a.session.ID != firstID || len(a.session.Messages) != 2 {
		t.Fatalf("opened session = %+v", a.session)
	}
	if err := a.OpenSession(ctx, secondID); err != nil {
		t.Fatal(err)
	}
	if a.session.Effort != "high" || !a.session.PlanOnly {
		t.Fatalf("second session settings = %+v", a.session)
	}
	// Deleting the active chat starts a fresh draft with the same settings and
	// leaves the other saved conversation intact.
	if err := a.DeleteSession(ctx, secondID); err != nil {
		t.Fatal(err)
	}
	if a.session.ID == secondID || len(a.session.Messages) != 0 || a.session.Effort != "high" || !a.session.PlanOnly {
		t.Fatalf("replacement draft = %+v", a.session)
	}
	if _, err := a.store.LoadSession(ctx, secondID); err == nil {
		t.Fatal("deleted active session still exists")
	}
	sessions, err := a.Sessions(ctx)
	if err != nil || len(sessions) != 1 || sessions[0].ID != firstID {
		t.Fatalf("sessions after active delete = %+v, %v", sessions, err)
	}
	if err := a.DeleteSession(ctx, firstID); err != nil {
		t.Fatal(err)
	}
	if sessions, _ := a.Sessions(ctx); len(sessions) != 0 {
		t.Fatalf("sessions after deleting inactive = %+v", sessions)
	}
}
