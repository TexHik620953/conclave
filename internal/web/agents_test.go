package web

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

func TestAgentKind(t *testing.T) {
	for id, want := range map[string]string{
		"main":          "chat",
		"master":        "master",
		"master-review": "reviewer",
		"board-CNC1":    "worker",
		"worker_123":    "worker",
		"agent_123":     "agent",
	} {
		if got := agentKind(id); got != want {
			t.Fatalf("agentKind(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestTrackAgentLifecycle(t *testing.T) {
	s := NewServer()
	ws := &workspace{ID: "ws_1", agents: map[string]*AgentInfo{}}
	started := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	s.trackAgent(ws, domain.Event{
		Type: "agent.started", AgentID: "worker_123", SessionID: "ses_1",
		Time: started, Payload: map[string]any{"model": "ollama/qwen3.5:9b"},
	})
	info := ws.agents["worker_123"]
	if info == nil || info.Kind != "worker" || info.Provider != "ollama" || info.Model != "qwen3.5:9b" || info.Phase != "starting" {
		t.Fatalf("started agent = %#v", info)
	}
	s.trackAgent(ws, domain.Event{
		Type: "tool.started", AgentID: "worker_123", Time: started.Add(time.Second),
		Payload: map[string]any{"call": domain.ToolCall{Name: "shell", Arguments: "{}"}},
	})
	info = ws.agents["worker_123"]
	if info.Phase != "tool" || info.CurrentTool != "shell" {
		t.Fatalf("tool state = %#v", info)
	}
	s.trackAgent(ws, domain.Event{
		Type: "tool.completed", AgentID: "worker_123", Time: started.Add(2 * time.Second),
		Payload: map[string]any{"name": "shell"},
	})
	info = ws.agents["worker_123"]
	if info.Phase != "thinking" || info.CurrentTool != "" {
		t.Fatalf("completed tool state = %#v", info)
	}
	s.trackAgent(ws, domain.Event{
		Type: "usage.updated", AgentID: "worker_123", Time: started.Add(3 * time.Second),
		Payload: domain.UsageRecord{
			Provider: "ollama", Model: "qwen3.5:9b",
			InputTokens: 100, OutputTokens: 20, CachedTokens: 40, ReasoningTokens: 5,
			Requests: 1, LastContext: 80, ContextWindow: 8192,
		},
	})
	info = ws.agents["worker_123"]
	if info.InputTokens != 100 || info.OutputTokens != 20 || info.CachedTokens != 40 || info.ReasoningTokens != 5 ||
		info.Requests != 1 || info.LastContext != 80 || info.ContextWindow != 8192 {
		t.Fatalf("usage state = %#v", info)
	}
	s.trackAgent(ws, domain.Event{
		Type: "agent.finished", AgentID: "worker_123", Time: started.Add(4 * time.Second),
	})
	if _, ok := ws.agents["worker_123"]; ok {
		t.Fatal("finished agent was not removed")
	}
}

func TestAgentsListMissingWorkspace(t *testing.T) {
	s := NewServer()
	w := httptest.NewRecorder()
	s.agentsList(w, httptest.NewRequest(http.MethodGet, "/api/agents?id=missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body)
	}
}
