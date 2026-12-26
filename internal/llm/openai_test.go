package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func TestStreamTermination(t *testing.T) {
	for _, tc := range []struct{ name, data, want string }{
		{"eof", `{"choices":[{"delta":{"content":"partial"}}]}`, "disconnected"},
		{"limit", `{"choices":[{"delta":{"content":"partial"},"finish_reason":"length"}]}`, "output limit"},
		{"filtered", `{"choices":[{"delta":{},"finish_reason":"content_filter"}]}`, "content_filter"},
		{"empty", `{"choices":[{"delta":{},"finish_reason":"stop"}]}`, "no answer"},
		{"thinking", `{"choices":[{"delta":{"reasoning":"thinking"},"finish_reason":"stop"}]}`, "without producing"},
		{"broken", `{"choices":`, "invalid provider stream"},
		{"incomplete tool", `{"choices":[{"delta":{"tool_calls":[{"function":{"name":"write_file","arguments":"{"}}]},"finish_reason":"length"}]}`, "output limit"},
		{"stop", `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintln(w, "data:", tc.data)
			}))
			defer srv.Close()
			got, err := Collect(context.Background(), NewOpenAI(config.Provider{BaseURL: srv.URL}), Model{ID: "m"}, Request{})
			if (tc.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
			if len(got.ToolCalls) != 0 || strings.Contains(tc.data, "partial") && got.Content != "partial" {
				t.Fatal(got)
			}
		})
	}
}

func TestRetryAfterHeaderAndJitterDelay(t *testing.T) {
	if got := parseRetryAfter("2", time.Now()); got != 2*time.Second {
		t.Fatalf("seconds retry-after = %s", got)
	}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	if got := parseRetryAfter(now.Add(3*time.Second).Format(http.TimeFormat), now); got != 3*time.Second {
		t.Fatalf("date retry-after = %s", got)
	}
	oldSleep, oldJitter := retrySleep, retryJitter
	defer func() { retrySleep, retryJitter = oldSleep, oldJitter }()
	var slept []time.Duration
	retrySleep = func(ctx context.Context, d time.Duration) error {
		slept = append(slept, d)
		return nil
	}
	retryJitter = func() time.Duration { return 77 * time.Millisecond }
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.Header().Set("Retry-After", "1")
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer srv.Close()
	got, err := Collect(context.Background(), NewOpenAI(config.Provider{BaseURL: srv.URL}), Model{ID: "m"}, Request{})
	if err != nil || got.Content != "ok" || len(slept) != 1 || slept[0] != time.Second {
		t.Fatalf("result=%#v err=%v slept=%v", got, err, slept)
	}
	if d := retryDelay(1, 0); d < 577*time.Millisecond || d > 600*time.Millisecond {
		t.Fatalf("jittered delay = %s", d)
	}
}

func TestStreamRecordsTransportRetriesSeparately(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
		fmt.Fprintln(w, "data: [DONE]")
	}))
	defer srv.Close()
	got, err := Collect(context.Background(), NewOpenAI(config.Provider{BaseURL: srv.URL}), Model{ID: "m"}, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "ok" || got.Usage.Requests != 1 || got.Usage.TransportRetries != 1 {
		t.Fatalf("result = %#v", got)
	}
}

func TestOllamaQwenRecovery(t *testing.T) {
	for _, finish := range []string{"length", "stop"} {
		t.Run(finish, func(t *testing.T) {
			var count atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req apiRequest
				if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
					t.Error(err)
				}
				if count.Add(1) == 1 {
					fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"thinking\"},\"finish_reason\":%q}]}\n", finish)
				} else {
					if req.Reasoning != "none" || len(req.Messages) != 1 || req.Messages[0].Content != "test" {
						t.Error("did not preserve the prompt or disable thinking")
					}
					fmt.Fprintln(w, `data: {"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
				}
			}))
			defer srv.Close()
			got, err := Collect(context.Background(), NewOpenAI(config.Provider{BaseURL: srv.URL}),
				Model{Provider: "ollama", ID: "qwen3.5:9b"}, Request{Messages: []domain.Message{{Role: domain.RoleUser, Content: "test"}}})
			if err != nil || got.Content != "ok" || got.Usage.Requests != 2 || count.Load() != 2 {
				t.Fatal(got, err)
			}
		})
	}
}

func TestStreamAssemblesToolCallsAndUsage(t *testing.T) {
	var sawParameters bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		tools, _ := body["tools"].([]any)
		if len(tools) == 1 {
			fn, _ := tools[0].(map[string]any)["function"].(map[string]any)
			_, sawParameters = fn["parameters"]
			if fn["description"] != "read" {
				t.Error("missing tool description")
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, line := range []string{
			`data: {"choices":[{"delta":{"content":"hi"}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"read_file","arguments":"{\"path\":"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"x\"}"}}]}}]}`,
			`data: {"choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":2}}}`,
			`data: [DONE]`,
		} {
			_, _ = w.Write([]byte(line + "\n\n"))
		}
	}))
	defer srv.Close()
	c := NewOpenAI(config.Provider{BaseURL: srv.URL})
	model := Model{ID: "m", MaxOutput: 100}
	var text string
	var calls []domain.ToolCall
	var usage domain.Usage
	err := c.Stream(context.Background(), model, Request{
		Messages: []domain.Message{{Role: domain.RoleUser, Content: "go"}},
		Tools:    []Tool{{Name: "read_file", Description: "read", Parameters: map[string]any{"type": "object"}}},
	}, func(e Event) error {
		switch e.Type {
		case EventText:
			text += e.Text
		case EventTool:
			calls = append(calls, e.ToolCall)
		case EventUsage:
			usage = e.Usage
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawParameters {
		t.Fatal("tool parameters were not sent as an object")
	}
	if text != "hi" {
		t.Fatalf("text = %q", text)
	}
	if len(calls) != 1 || calls[0].Name != "read_file" || !strings.Contains(calls[0].Arguments, `"x"`) {
		t.Fatalf("calls = %#v", calls)
	}
	if usage.PromptTokens != 10 || usage.CompletionTokens != 5 {
		t.Fatalf("usage = %#v", usage)
	}
}

func TestMessagesAlwaysCarryContentField(t *testing.T) {
	c := NewOpenAI(config.Provider{BaseURL: "http://example.com"})
	body, err := c.buildRequest(Model{ID: "m", MaxOutput: 100}, Request{
		Messages: []domain.Message{
			{Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "c1", Name: "shell", Arguments: "{}"}}},
			{Role: domain.RoleTool, ToolCallID: "c1", Content: ""},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		Messages []map[string]any `json:"messages"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	for i, m := range payload.Messages {
		if _, ok := m["content"]; !ok {
			t.Fatalf("message %d has no content field: %#v", i, m)
		}
	}
}

func TestReasoningEffortRequiresEffortCapability(t *testing.T) {
	c := NewOpenAI(config.Provider{BaseURL: "http://example.com"})
	for _, tc := range []struct {
		name string
		cap  config.Capabilities
		want string
	}{
		{"reasoning-only", config.Capabilities{Reasoning: true}, ""},
		{"effort", config.Capabilities{Effort: true}, "medium"},
	} {
		body, err := c.buildRequest(Model{ID: "m", Capabilities: tc.cap}, Request{
			Messages: []domain.Message{{Role: domain.RoleUser, Content: "hello"}}, Effort: "medium",
		})
		if err != nil {
			t.Fatal(err)
		}
		var payload struct {
			Reasoning string `json:"reasoning_effort"`
		}
		if err := json.Unmarshal(body, &payload); err != nil {
			t.Fatal(err)
		}
		if payload.Reasoning != tc.want {
			t.Fatalf("%s: reasoning_effort = %q, want %q", tc.name, payload.Reasoning, tc.want)
		}
	}
}

func TestCompletionLimitIsCapped(t *testing.T) {
	c := NewOpenAI(config.Provider{BaseURL: "http://example.com"})
	body, err := c.buildRequest(Model{ID: "m", MaxOutput: 1_000_000, Context: 128000}, Request{Messages: []domain.Message{{Role: domain.RoleUser, Content: "hello"}}})
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		MaxTokens int `json:"max_tokens"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.MaxTokens > 32768 || payload.MaxTokens <= 0 {
		t.Fatalf("max_tokens = %d", payload.MaxTokens)
	}
}
