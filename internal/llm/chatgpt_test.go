package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

func TestChatGPTResponsesStreamAndRequest(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	if err := saveChatGPTCredentials(&ChatGPTCredentials{
		Email: "u@example.com", Issuer: chatgptIssuer, Subject: "user-1", ClientID: "oaiapp_test",
		AccessToken: "access-token", RefreshToken: "refresh-token", ExpiresAt: time.Now().Add(time.Hour).Format(time.RFC3339),
		Scopes: []string{"openid", chatgptPlanScope},
	}); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Fatalf("path = %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer access-token" {
			t.Fatalf("authorization = %q", got)
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body["store"] != false || body["stream"] != true || body["model"] != "gpt-test" {
			t.Fatalf("request body = %#v", body)
		}
		tools, _ := body["tools"].([]any)
		if len(tools) != 1 {
			t.Fatalf("tools = %#v", tools)
		}
		tool := tools[0].(map[string]any)
		if tool["type"] != "function" || tool["name"] != "shell" {
			t.Fatalf("tool = %#v", tool)
		}
		input, _ := body["input"].([]any)
		foundToolOutput := false
		for _, raw := range input {
			item, _ := raw.(map[string]any)
			if item["type"] == "function_call_output" && item["call_id"] == "call_1" && item["output"] == "result" {
				foundToolOutput = true
			}
		}
		if !foundToolOutput {
			t.Fatalf("function_call_output missing: %#v", input)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`event: response.reasoning_summary_text.delta`,
			`data: {"type":"response.reasoning_summary_text.delta","delta":"thinking"}`,
			`event: response.output_text.delta`,
			`data: {"type":"response.output_text.delta","delta":"hi"}`,
			`data: {"type":"response.output_item.added","output_index":1,"item":{"type":"function_call","id":"fc_1","call_id":"call_2","name":"read_file","arguments":""}}`,
			`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"{\"path\":"}`,
			`data: {"type":"response.function_call_arguments.delta","item_id":"fc_1","delta":"\"x\"}"}`,
			`data: {"type":"response.function_call_arguments.done","item_id":"fc_1","arguments":"{\"path\":\"x\"}"}`,
			`data: {"type":"response.completed","response":{"status":"completed","usage":{"input_tokens":20,"output_tokens":5,"input_tokens_details":{"cached_tokens":3},"output_tokens_details":{"reasoning_tokens":2}}}}`,
		} {
			fmt.Fprintln(w, line)
		}
	}))
	defer srv.Close()
	client := NewChatGPT(srv.URL+"/v1", 5*time.Second, 5*time.Second)
	var text, reasoning string
	var calls []domain.ToolCall
	var usage domain.Usage
	done := false
	err := client.Stream(context.Background(), Model{ID: "gpt-test", Context: 100000, MaxOutput: 8192}, Request{
		Messages: []domain.Message{
			{Role: domain.RoleUser, Content: "do"},
			{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "call_1", Name: "shell", Arguments: `{"command":"echo hi"}`}}},
			{Role: domain.RoleTool, ToolCallID: "call_1", Content: "result"},
		},
		Tools: []Tool{{Name: "shell", Description: "run", Parameters: map[string]any{"type": "object"}}},
	}, func(e Event) error {
		switch e.Type {
		case EventText:
			text += e.Text
		case EventReason:
			reasoning += e.Text
		case EventTool:
			calls = append(calls, e.ToolCall)
		case EventUsage:
			usage = e.Usage
		case EventDone:
			done = true
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if text != "hi" || reasoning != "thinking" || !done {
		t.Fatalf("text=%q reasoning=%q done=%v", text, reasoning, done)
	}
	if len(calls) != 1 || calls[0].ID != "call_2" || calls[0].Name != "read_file" || calls[0].Arguments != `{"path":"x"}` {
		t.Fatalf("tool calls = %#v", calls)
	}
	if usage.PromptTokens != 20 || usage.CompletionTokens != 5 || usage.CachedTokens != 3 || usage.ReasoningTokens != 2 || usage.Requests != 1 {
		t.Fatalf("usage = %#v", usage)
	}
}
