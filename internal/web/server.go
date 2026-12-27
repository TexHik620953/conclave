package web

import (
	"context"
	"embed"
	"net/http"
	"strings"
	"sync"

	"github.com/texhik/conclave/internal/app"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/event"
	"github.com/texhik/conclave/internal/llm"
)

//go:embed all:dist
var embedded embed.FS

type Server struct {
	lifecycle  sync.RWMutex
	trash      func(string) error
	mu         sync.Mutex
	workspaces map[string]*workspace
	registry   *workspaceRegistry
	global     *event.Bus
	generation string
	journal    serverJournal
	openaiMu   sync.Mutex
	openaiAuth *llm.ChatGPTLogin
	pending    bool
	openaiErr  string

	opsMu      sync.Mutex
	operations map[string]*operationEntry
}

type workspace struct {
	ID     string
	Path   string
	App    *app.App
	mu     sync.Mutex
	cancel context.CancelFunc

	agentMu sync.Mutex
	agents  map[string]*AgentInfo

	revMu     sync.Mutex
	revisions map[string]int64
}

func NewServer() *Server {
	return &Server{trash: moveToTrash, workspaces: map[string]*workspace{}, registry: newRegistry(), global: event.New(), generation: domain.NewID("gen"), operations: map[string]*operationEntry{}}
}

func (ws *workspace) noteEvent(ev domain.Event) {
	ws.revMu.Lock()
	defer ws.revMu.Unlock()
	if ws.revisions == nil {
		ws.revisions = map[string]int64{}
	}
	inc := func(name string) { ws.revisions[name]++ }
	inc("state")
	typ := ev.Type
	switch {
	case typ == "question.created" || typ == "question.updated" || typ == "question.answered" ||
		typ == "question.deleted" || typ == "question.escalated":
		inc("questions")
	case typ == "usage.updated" || typ == "workspace.finished" || typ == "task.finished" ||
		typ == "queue.changed" || typ == "board.changed" || typ == "run.phase_changed":
		inc("usage")
	}
	switch {
	case typ == "board.changed" || typ == "task.finished" || typ == "queue.changed" ||
		typ == "plan.approved" || typ == "plan.ready" || typ == "merge.completed" ||
		typ == "merge.conflict" || typ == "run.phase_changed" || typ == "branch.reviewed":
		inc("board")
	}
	switch {
	case typ == "agent.started" || typ == "agent.finished" || typ == "agent.error" ||
		typ == "agent.cancelled" || typ == "assistant.started" || typ == "assistant.completed" ||
		typ == "tool.started" || typ == "tool.completed" || typ == "tool.failed" ||
		typ == "usage.updated" || typ == "queue.changed" || typ == "task.finished":
		inc("agents")
	}
	switch {
	case typ == "assistant.started" || typ == "assistant.delta" || typ == "assistant.reasoning" ||
		typ == "assistant.completed" || typ == "tool.started" || typ == "tool.completed" ||
		typ == "tool.failed" || typ == "workspace.finished" || typ == "session.error" ||
		typ == "agent.finished" || typ == "agent.error":
		inc("transcript")
	}
}

func (ws *workspace) portfolio() map[string]int64 {
	ws.revMu.Lock()
	defer ws.revMu.Unlock()
	out := map[string]int64{"state": 1, "board": 1, "questions": 1, "usage": 1, "agents": 1, "transcript": 1}
	for key, value := range ws.revisions {
		out[key] = value + 1
	}
	return out
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", s.health)
	mux.HandleFunc("/api/logs", s.logsHandler)
	mux.HandleFunc("/api/fs", s.fsList)
	mux.HandleFunc("/api/workspace/open", s.openWorkspace)
	mux.HandleFunc("/api/workspace", s.deleteWorkspace)
	mux.Handle("POST /api/workspace/trash", http.NewCrossOriginProtection().Handler(s.idempotent(s.trashWorkspace)))
	mux.HandleFunc("/api/workspaces", s.workspacesList)
	mux.HandleFunc("/api/state", s.state)
	mux.HandleFunc("/api/transcript", s.transcript)
	mux.HandleFunc("/api/message", s.idempotent(s.message))
	mux.HandleFunc("/api/chat/revert", s.idempotent(s.revert))
	mux.HandleFunc("/api/chat/fork", s.idempotent(s.fork))
	mux.HandleFunc("/api/chat/regenerate", s.idempotent(s.regenerate))
	mux.HandleFunc("/api/chat/continue", s.idempotent(s.continueChat))
	mux.HandleFunc("/api/cancel", s.idempotent(s.cancel))
	mux.HandleFunc("/api/model", s.idempotent(s.model))
	mux.HandleFunc("/api/profile", s.idempotent(s.profile))
	mux.HandleFunc("/api/effort", s.idempotent(s.effort))
	mux.HandleFunc("/api/plan-only", s.idempotent(s.planOnly))
	mux.HandleFunc("/api/session/new", s.idempotent(s.newSession))
	mux.HandleFunc("/api/sessions/open", s.idempotent(s.openSession))
	mux.HandleFunc("/api/session/delete", s.idempotent(s.deleteSession))
	mux.HandleFunc("/api/session/rename", s.idempotent(s.renameSession))
	mux.HandleFunc("/api/compact", s.idempotent(s.compact))
	mux.HandleFunc("/api/conclave/action", s.idempotent(s.conclaveAction))
	mux.HandleFunc("/api/conclave/preview", s.conclavePreview)
	mux.HandleFunc("/api/conclave/apply", s.idempotent(s.conclaveApply))
	mux.HandleFunc("/api/config", s.configGet)
	mux.HandleFunc("/api/config/providers", s.configProvider)
	mux.HandleFunc("/api/config/key", s.configKey)
	mux.HandleFunc("/api/config/model", s.configModel)
	mux.HandleFunc("/api/config/profile", s.configProfile)
	mux.HandleFunc("/api/config/default-profile", s.configDefaultProfile)
	mux.HandleFunc("/api/config/mcp", s.configMCP)
	mux.HandleFunc("/api/config/search", s.configSearch)
	mux.HandleFunc("/api/config/server", s.configServer)
	mux.HandleFunc("/api/config/test", s.configTest)
	mux.HandleFunc("/api/config/openai/login", s.openaiLoginStart)
	mux.HandleFunc("/api/config/openai/status", s.openaiLoginStatus)
	mux.HandleFunc("/api/config/openai/logout", s.openaiLogout)
	mux.HandleFunc("/api/providers/models", s.providerModels)
	mux.HandleFunc("/api/questions", s.idempotent(s.questionsList))
	mux.HandleFunc("/api/questions/answer", s.idempotent(s.questionsAnswer))
	mux.HandleFunc("/api/usage", s.usageView)
	mux.HandleFunc("/api/usage/export", s.usageExport)
	mux.HandleFunc("/api/agents", s.agentsList)
	mux.HandleFunc("/api/project/bind", s.idempotent(s.bindProject))
	mux.HandleFunc("/api/board", s.board)
	mux.HandleFunc("/api/board/run", s.boardRun)
	mux.HandleFunc("/api/board/task", s.idempotent(s.boardTask))
	mux.HandleFunc("/api/board/transition", s.idempotent(s.boardTransition))
	mux.HandleFunc("/api/board/comment", s.idempotent(s.boardComment))
	mux.HandleFunc("/api/board/task/detail", s.boardTaskDetail)
	mux.HandleFunc("/api/board/task/logs", s.boardTaskLogs)
	mux.HandleFunc("/api/board/queue", s.idempotent(s.boardQueue))
	mux.HandleFunc("/ws", s.websocket)
	mux.HandleFunc("/ws/global", s.globalWebsocket)
	mux.Handle("/", spaHandler())
	// Closing an App must not race a command starting work or an open
	// recreating the database. Websocket subscriptions end via App.Close.
	return s.journal.observeAPI(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			_, pattern := mux.Handler(r)
			if pattern == "POST /api/workspace/trash" || (pattern == "/api/workspace" && r.Method == http.MethodDelete) {
				s.lifecycle.Lock()
				defer s.lifecycle.Unlock()
			} else {
				s.lifecycle.RLock()
				defer s.lifecycle.RUnlock()
			}
		}
		mux.ServeHTTP(w, r)
	}))
}
