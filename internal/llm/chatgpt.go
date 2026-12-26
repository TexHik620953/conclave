package llm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

// ChatGPT is an OpenAI Responses API client authenticated with a ChatGPT
// Sign-in (OAuth) access token instead of an API key.
type ChatGPT struct {
	baseURL           string
	http              *http.Client
	firstTokenTimeout time.Duration
	idleTimeout       time.Duration
}

func NewChatGPT(baseURL string, firstToken, idle time.Duration) *ChatGPT {
	if firstToken <= 0 {
		firstToken = durationEnv("CONCLAVE_LLM_FIRST_TOKEN_TIMEOUT", 180*time.Second)
	}
	if idle <= 0 {
		idle = durationEnv("CONCLAVE_LLM_IDLE_TIMEOUT", 180*time.Second)
	}
	return &ChatGPT{
		baseURL: strings.TrimRight(baseURL, "/"),
		http: &http.Client{
			Transport: &http.Transport{ResponseHeaderTimeout: firstToken + 30*time.Second},
		},
		firstTokenTimeout: firstToken,
		idleTimeout:       idle,
	}
}

type responsesTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type responsesReasoning struct {
	Effort string `json:"effort"`
}

type responsesRequest struct {
	Model           string              `json:"model"`
	Instructions    string              `json:"instructions,omitempty"`
	Input           []any               `json:"input"`
	Tools           []responsesTool     `json:"tools,omitempty"`
	Stream          bool                `json:"stream"`
	Store           bool                `json:"store"`
	MaxOutputTokens int                 `json:"max_output_tokens,omitempty"`
	Temperature     *float64            `json:"temperature,omitempty"`
	Reasoning       *responsesReasoning `json:"reasoning,omitempty"`
}

type chatgptHTTPError struct {
	Status     int
	Body       string
	RetryAfter time.Duration
}

func (e *chatgptHTTPError) Error() string {
	return fmt.Sprintf("provider HTTP %d: %s", e.Status, strings.TrimSpace(e.Body))
}

func (c *ChatGPT) buildRequest(model Model, req Request) ([]byte, error) {
	var instructions []string
	input := make([]any, 0, len(req.Messages)*2)
	for _, m := range req.Messages {
		switch m.Role {
		case domain.RoleSystem:
			if strings.TrimSpace(m.Content) != "" {
				instructions = append(instructions, m.Content)
			}
		case domain.RoleUser:
			input = append(input, map[string]any{"role": "user", "content": m.Content})
		case domain.RoleAssistant:
			if strings.TrimSpace(m.Content) != "" {
				input = append(input, map[string]any{"role": "assistant", "content": m.Content})
			}
			for _, tc := range m.ToolCalls {
				args := tc.Arguments
				if strings.TrimSpace(args) == "" {
					args = "{}"
				}
				input = append(input, map[string]any{
					"type": "function_call", "call_id": tc.ID, "name": tc.Name, "arguments": args,
				})
			}
		case domain.RoleTool:
			input = append(input, map[string]any{
				"type": "function_call_output", "call_id": m.ToolCallID, "output": m.Content,
			})
		}
	}
	if len(input) == 0 {
		input = append(input, map[string]any{"role": "user", "content": ""})
	}
	tools := make([]responsesTool, 0, len(req.Tools))
	for _, t := range req.Tools {
		tools = append(tools, responsesTool{Type: "function", Name: t.Name, Description: t.Description, Parameters: t.Parameters})
	}
	out := responsesRequest{
		Model:        model.ID,
		Instructions: strings.Join(instructions, "\n\n"),
		Input:        input,
		Tools:        tools,
		Stream:       true,
		Store:        false,
	}
	maxOut := req.MaxTokens
	if maxOut == 0 {
		maxOut = model.MaxOutput
	}
	if maxOut <= 0 {
		maxOut = 8192
	}
	const maxSafeOutput = 32768
	if maxOut > maxSafeOutput {
		maxOut = maxSafeOutput
	}
	if model.Context > 0 {
		estimated := estimateResponsesTokens(out.Instructions, input, tools)
		remaining := model.Context - estimated - 512
		if remaining < 512 {
			return nil, fmt.Errorf("context window exceeded: estimated input %d leaves no room for output in %d tokens; compact the conversation", estimated, model.Context)
		}
		if maxOut > remaining {
			maxOut = remaining
		}
	}
	out.MaxOutputTokens = maxOut
	if req.Temperature > 0 {
		t := req.Temperature
		out.Temperature = &t
	}
	if req.Effort != "" && model.Capabilities.Effort {
		effort := req.Effort
		if model.EffortMap != nil {
			if v, ok := model.EffortMap[effort]; ok {
				effort = v
			}
		}
		if effort == "ultra" {
			effort = "high"
		}
		out.Reasoning = &responsesReasoning{Effort: effort}
	}
	return json.Marshal(out)
}

func estimateResponsesTokens(instructions string, input []any, tools []responsesTool) int {
	chars := len(instructions)
	if b, err := json.Marshal(input); err == nil {
		chars += len(b)
	}
	if b, err := json.Marshal(tools); err == nil {
		chars += len(b)
	}
	return chars/3 + len(input)*4 + 32
}

type responsesOutputItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	CallID    string `json:"call_id"`
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
	Role      string `json:"role"`
}

type responsesAPIError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

type responsesEnvelope struct {
	ID                string             `json:"id"`
	Status            string             `json:"status"`
	Error             *responsesAPIError `json:"error"`
	IncompleteDetails *struct {
		Reason string `json:"reason"`
	} `json:"incomplete_details"`
	Usage *responsesUsage `json:"usage"`
}

type responsesStreamEvent struct {
	Type        string               `json:"type"`
	Delta       string               `json:"delta"`
	ItemID      string               `json:"item_id"`
	OutputIndex int                  `json:"output_index"`
	Arguments   string               `json:"arguments"`
	Item        *responsesOutputItem `json:"item"`
	Response    *responsesEnvelope   `json:"response"`
	Error       *responsesAPIError   `json:"error"`
	Code        string               `json:"code"`
	Message     string               `json:"message"`
}

func (c *ChatGPT) Stream(ctx context.Context, model Model, req Request, sink func(Event) error) error {
	body, err := c.buildRequest(model, req)
	if err != nil {
		return err
	}
	var lastErr error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			if err := retrySleep(ctx, retryDelay(attempt, retryAfterOf(lastErr))); err != nil {
				return err
			}
		}
		emitted := false
		err := c.streamOnce(ctx, body, model, attempt, func(e Event) error {
			if e.Type != EventDone {
				emitted = true
			}
			return sink(e)
		})
		if err == nil {
			return nil
		}
		lastErr = err
		if emitted {
			return err
		}
		var he *chatgptHTTPError
		if errors.As(err, &he) {
			if he.Status == 401 {
				if _, rerr := RefreshChatGPTAccessToken(ctx); rerr == nil {
					continue
				} else {
					return rerr
				}
			}
			if he.Status == 408 || he.Status == 409 || he.Status == 429 || he.Status >= 500 {
				continue
			}
			return err
		}
		if errors.Is(err, errProviderTimeout) {
			continue
		}
		return err
	}
	return lastErr
}

func (c *ChatGPT) streamOnce(ctx context.Context, body []byte, model Model, transportRetries int, sink func(Event) error) error {
	token, err := ChatGPTAccessToken(ctx)
	if err != nil {
		return err
	}
	idleCtx, idleCancel := context.WithCancel(ctx)
	defer idleCancel()
	timer := time.AfterFunc(c.firstTokenTimeout, idleCancel)
	defer timer.Stop()
	gotData := false
	httpReq, err := http.NewRequestWithContext(idleCtx, http.MethodPost, c.baseURL+"/responses", bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+token)
	resp, err := c.http.Do(httpReq)
	if err != nil {
		if idleCtx.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("%w: no response from model (first token %s / idle %s)", errProviderTimeout, c.firstTokenTimeout, c.idleTimeout)
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
		text := strings.TrimSpace(string(b))
		if resp.StatusCode == 401 || resp.StatusCode == 403 {
			text += " вЂ” check that Sign in with ChatGPT is active and has plan-usage permission"
		}
		return &chatgptHTTPError{Status: resp.StatusCode, Body: text, RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After"), time.Now())}
	}

	type callState struct {
		ID, Name, Args string
	}
	calls := map[string]*callState{}
	var order []string
	getCall := func(key string) *callState {
		if cs := calls[key]; cs != nil {
			return cs
		}
		cs := &callState{}
		calls[key] = cs
		order = append(order, key)
		return cs
	}
	var usage domain.Usage
	visible, reasoning, done := false, false, false
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 8*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, ":") || strings.HasPrefix(line, "event:") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		var ev responsesStreamEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return fmt.Errorf("invalid provider stream: %w", err)
		}
		if ev.Type == "" {
			continue
		}
		if strings.HasPrefix(ev.Type, "response.") || ev.Type == "error" {
			gotData = true
			timer.Reset(c.idleTimeout)
		}
		switch ev.Type {
		case "response.output_text.delta":
			visible = visible || strings.TrimSpace(ev.Delta) != ""
			if ev.Delta != "" {
				if err := sink(Event{Type: EventText, Text: ev.Delta}); err != nil {
					return err
				}
			}
		case "response.reasoning_summary_text.delta", "response.reasoning_text.delta", "response.reasoning.delta":
			reasoning = reasoning || ev.Delta != ""
			if ev.Delta != "" {
				if err := sink(Event{Type: EventReason, Text: ev.Delta}); err != nil {
					return err
				}
			}
		case "response.output_item.added", "response.output_item.done":
			if ev.Item != nil && ev.Item.Type == "function_call" {
				key := ev.Item.ID
				if key == "" {
					key = ev.Item.CallID
				}
				if key == "" {
					key = fmt.Sprintf("idx_%d", ev.OutputIndex)
				}
				cs := getCall(key)
				if ev.Item.CallID != "" {
					cs.ID = ev.Item.CallID
				}
				if ev.Item.Name != "" {
					cs.Name = ev.Item.Name
				}
				if ev.Item.Arguments != "" {
					cs.Args = ev.Item.Arguments
				}
			}
		case "response.function_call_arguments.delta":
			key := ev.ItemID
			if key == "" {
				key = fmt.Sprintf("idx_%d", ev.OutputIndex)
			}
			cs := getCall(key)
			cs.Args += ev.Delta
		case "response.function_call_arguments.done":
			key := ev.ItemID
			if key == "" {
				key = fmt.Sprintf("idx_%d", ev.OutputIndex)
			}
			cs := getCall(key)
			if ev.Arguments != "" {
				cs.Args = ev.Arguments
			}
		case "response.completed":
			if ev.Response != nil && ev.Response.Usage != nil {
				usage.PromptTokens = ev.Response.Usage.InputTokens
				usage.CompletionTokens = ev.Response.Usage.OutputTokens
				usage.CachedTokens = ev.Response.Usage.InputTokensDetails.CachedTokens
				usage.ReasoningTokens = ev.Response.Usage.OutputTokensDetails.ReasoningTokens
			}
			done = true
		case "response.failed":
			msg := "response failed"
			if ev.Response != nil && ev.Response.Error != nil {
				msg = responsesErrorMessage(ev.Response.Error)
			}
			return errors.New("ChatGPT " + msg)
		case "response.incomplete":
			reason := "incomplete"
			if ev.Response != nil && ev.Response.IncompleteDetails != nil && ev.Response.IncompleteDetails.Reason != "" {
				reason = ev.Response.IncompleteDetails.Reason
			}
			return fmt.Errorf("ChatGPT response incomplete: %s", reason)
		case "error":
			apiErr := ev.Error
			if apiErr == nil && (ev.Code != "" || ev.Message != "") {
				apiErr = &responsesAPIError{Code: ev.Code, Message: ev.Message}
			}
			if apiErr != nil {
				return errors.New("ChatGPT " + responsesErrorMessage(apiErr))
			}
			return errors.New("ChatGPT response error")
		}
	}
	if err := scanner.Err(); err != nil {
		if idleCtx.Err() != nil && ctx.Err() == nil {
			return fmt.Errorf("%w: no model response (first token %s / idle %s)", errProviderTimeout, c.firstTokenTimeout, c.idleTimeout)
		}
		return err
	}
	if idleCtx.Err() != nil && ctx.Err() == nil {
		return fmt.Errorf("%w: no model response (first token %s / idle %s)", errProviderTimeout, c.firstTokenTimeout, c.idleTimeout)
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !gotData {
		return errors.New("provider returned an empty response stream")
	}
	if !done {
		return errors.New("provider disconnected before completing the response")
	}
	usage.Requests = 1
	usage.TransportRetries = transportRetries
	if err := sink(Event{Type: EventUsage, Usage: usage}); err != nil {
		return err
	}
	for i, key := range order {
		cs := calls[key]
		if cs.Name == "" {
			return errors.New("provider returned an incomplete tool call")
		}
		if cs.ID == "" {
			cs.ID = fmt.Sprintf("call_%d", i)
		}
		if cs.Args == "" {
			cs.Args = "{}"
		}
		if err := sink(Event{Type: EventTool, ToolCall: domain.ToolCall{ID: cs.ID, Name: cs.Name, Arguments: cs.Args}}); err != nil {
			return err
		}
	}
	if !visible && len(order) == 0 {
		if reasoning {
			return errReasoningOnly
		}
		return errors.New("model returned no answer or tool calls")
	}
	return sink(Event{Type: EventDone})
}

func responsesErrorMessage(e *responsesAPIError) string {
	if e == nil {
		return "response error"
	}
	msg := e.Code
	if e.Message != "" {
		if msg != "" {
			msg += ": "
		}
		msg += e.Message
	}
	if msg == "" {
		msg = "response error"
	}
	switch e.Code {
	case "subscription_sharing_usage_limit_exceeded":
		msg += " вЂ” ChatGPT plan usage limit reached; see https://chatgpt.com/settings/usage"
	case "subscription_sharing_user_not_eligible":
		msg += " вЂ” this ChatGPT account or workspace is not eligible for plan usage"
	case "subscription_sharing_unsupported_capability":
		msg += " вЂ” the request uses an unsupported model or capability"
	}
	return msg
}
