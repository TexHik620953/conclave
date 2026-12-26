package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/tools"
)

func testToolSpecs() []llm.Tool {
	return []llm.Tool{{Name: "write_file", Description: "write", Parameters: map[string]any{"type": "object"}}}
}

func checkPreparedGroups(t *testing.T, msgs []domain.Message) {
	t.Helper()
	pending := map[string]bool{}
	for _, m := range msgs {
		if !utf8.ValidString(m.Content) {
			t.Fatalf("invalid UTF-8 in %#v", m)
		}
		if m.Role != domain.RoleTool && len(pending) > 0 {
			for id := range pending {
				t.Fatalf("tool call %s has no result before next message", id)
			}
		}
		if m.Role == domain.RoleAssistant {
			for _, call := range m.ToolCalls {
				if !json.Valid([]byte(call.Arguments)) {
					t.Fatalf("invalid tool JSON in prepared request: %q", call.Arguments)
				}
				if pending[call.ID] {
					t.Fatalf("duplicate tool call %s", call.ID)
				}
				pending[call.ID] = true
			}
		}
		if m.Role == domain.RoleTool {
			if !pending[m.ToolCallID] {
				t.Fatalf("orphan tool result %s", m.ToolCallID)
			}
			delete(pending, m.ToolCallID)
		}
	}
	for id := range pending {
		t.Fatalf("unanswered tool call %s", id)
	}
}

func TestPrepareRequestMessagesCompactsGiantGroupsAndKeepsValidHistory(t *testing.T) {
	big := strings.Repeat("строка текста ", 20000)
	msgs := []domain.Message{
		{Role: domain.RoleSystem, Content: "system instructions"},
		{Role: domain.RoleUser, Content: "Original goal: " + big},
		{Role: domain.RoleAssistant, Content: "step", ToolCalls: []domain.ToolCall{
			{ID: "c1", Name: "write_file", Arguments: `{"path":"a.txt","content":"` + big + `"}`},
			{ID: "c2", Name: "read_file", Arguments: `{"path":"b.txt"}`},
		}},
		// Parallel results intentionally arrive in a different order.
		{Role: domain.RoleTool, ToolCallID: "c2", Name: "read_file", Content: "result2 " + big},
		{Role: domain.RoleTool, ToolCallID: "c1", Name: "write_file", Content: "result1 " + big},
		{Role: domain.RoleAssistant, Content: "latest summary"},
		{Role: domain.RoleUser, Content: "latest feedback " + strings.Repeat("x", 20000)},
	}
	model := llm.Model{Context: 8000, MaxOutput: 1000}
	prepared, stats, err := prepareRequestMessages(msgs, testToolSpecs(), model, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if !stats.Compacted || stats.EstimatedTokens > stats.LowTokens+200 || stats.EstimatedTokens > 8000 {
		t.Fatalf("stats = %#v", stats)
	}
	checkPreparedGroups(t, prepared)
	if len(prepared) == 0 || prepared[0].Role != domain.RoleSystem {
		t.Fatalf("system prefix lost: %#v", prepared)
	}
	if !strings.Contains(prepared[1].Content, "Original goal:") {
		t.Fatalf("goal lost: %q", prepared[1].Content)
	}
	// No tool call in the compacted request should be left with a huge raw argument.
	for _, m := range prepared {
		for _, call := range m.ToolCalls {
			if len(call.Arguments) > 4000 {
				t.Fatalf("huge tool arguments survived: %d", len(call.Arguments))
			}
		}
	}
}

func TestPrepareRequestMessagesRepairsIncompleteDuplicateAndCorruptGroups(t *testing.T) {
	msgs := []domain.Message{
		{Role: domain.RoleSystem, Content: "system"},
		{Role: domain.RoleUser, Content: "keep me"},
		{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{
			{ID: "a", Name: "read_file", Arguments: `{"path":`},
			{ID: "b", Name: "read_file", Arguments: `{"path":"ok.txt"}`},
		}},
		{Role: domain.RoleTool, ToolCallID: "b", Name: "read_file", Content: "ok"},
		{Role: domain.RoleTool, ToolCallID: "b", Name: "read_file", Content: "duplicate result"},
		// Missing result for call a is repaired without re-running the tool.
		{Role: domain.RoleTool, ToolCallID: "orphan", Name: "read_file", Content: "orphan"},
		{Role: domain.RoleUser, Content: "Привет, мир"},
	}
	prepared, _, err := prepareRequestMessages(msgs, testToolSpecs(), llm.Model{Context: 16000}, 0, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	checkPreparedGroups(t, prepared)
	foundRepaired := false
	for _, m := range prepared {
		if m.Role == domain.RoleTool && m.ToolCallID == "a" {
			foundRepaired = true
			if !strings.Contains(m.Content, "ERROR:") {
				t.Fatalf("missing repaired result: %#v", m)
			}
		}
	}
	if !foundRepaired {
		t.Fatalf("missing result not repaired: %#v", prepared)
	}
	if strings.Contains(fmt.Sprint(prepared), "orphan") || strings.Contains(fmt.Sprint(prepared), "duplicate result") {
		t.Fatalf("invalid tool result survived: %#v", prepared)
	}
}

func TestPrepareRequestMessagesStopsBeforeRequestWhenMandatoryDoesNotFit(t *testing.T) {
	msgs := []domain.Message{
		{Role: domain.RoleSystem, Content: strings.Repeat("system ", 5000)},
		{Role: domain.RoleUser, Content: "goal"},
	}
	_, _, err := prepareRequestMessages(msgs, testToolSpecs(), llm.Model{Context: 1000, MaxOutput: 256}, 0, 0, false)
	if !errors.Is(err, ErrContextBudget) {
		t.Fatalf("error = %v, want ErrContextBudget", err)
	}
}

type contextThenOKClient struct {
	calls       int
	contextFail int
	lastReq     llm.Request
	lastModel   llm.Model
}

func (c *contextThenOKClient) Stream(ctx context.Context, model llm.Model, req llm.Request, sink func(llm.Event) error) error {
	c.calls++
	c.lastReq = req
	c.lastModel = model
	if c.calls <= c.contextFail {
		return fmt.Errorf("context window exceeded before request")
	}
	_ = sink(llm.Event{Type: llm.EventText, Text: "done"})
	_ = sink(llm.Event{Type: llm.EventUsage, Usage: domain.Usage{PromptTokens: 10, CompletionTokens: 2, Requests: 1}})
	return sink(llm.Event{Type: llm.EventDone})
}

func TestRuntimeCanDisableContextBudgetSeparately(t *testing.T) {
	client := &contextThenOKClient{}
	long := strings.Repeat("large history ", 300)
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 1000, MaxOutput: 256},
		Client: client, System: "system", Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: tools.NewRegistry(), MaxSteps: 2,
		DisableContextBudget: true,
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: long}})
	if err != nil {
		t.Fatalf("disabled context budget run: %v", err)
	}
	if client.calls != 1 || len(res.Records) != 1 {
		t.Fatalf("calls=%d records=%d", client.calls, len(res.Records))
	}
	found := false
	for _, msg := range client.lastReq.Messages {
		if msg.Role == domain.RoleUser && msg.Content == long {
			found = true
		}
	}
	if !found {
		t.Fatalf("disabled context budget still compacted the message: %#v", client.lastReq.Messages)
	}
}

func TestRuntimeRebuildsContextOnceAndRecordsReason(t *testing.T) {
	client := &contextThenOKClient{contextFail: 1}
	rt := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000, MaxOutput: 1000},
		Client: client, System: "system", Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: tools.NewRegistry(), MaxSteps: 3,
	})
	res, err := rt.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "hello"}})
	if err != nil {
		t.Fatal(err)
	}
	if client.calls != 2 || len(res.Records) != 1 || res.Records[0].RetryReason != "context_rebuild" {
		t.Fatalf("calls=%d records=%#v", client.calls, res.Records)
	}
	checkPreparedGroups(t, client.lastReq.Messages)

	persistent := &contextThenOKClient{contextFail: 2}
	rt2 := New(Config{
		AgentID: "test", Model: llm.Model{Ref: "fake/model", Provider: "fake", ID: "model", Context: 16000, MaxOutput: 1000},
		Client: persistent, System: "system", Cwd: t.TempDir(), Mode: domain.ModeBuild, Tools: tools.NewRegistry(), MaxSteps: 3,
	})
	if _, err := rt2.Run(context.Background(), []domain.Message{{Role: domain.RoleUser, Content: "hello"}}); err == nil || !strings.Contains(err.Error(), "context rebuild failed") {
		t.Fatalf("persistent context failure = %v", err)
	}
	if persistent.calls != 2 {
		t.Fatalf("persistent context calls = %d, want 2 (one rebuild)", persistent.calls)
	}
}
