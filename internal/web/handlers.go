package web

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/texhik/conclave/internal/app"
	"github.com/texhik/conclave/internal/conclave"
	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/tracker"
	"github.com/texhik/conclave/internal/usage"
)

type postReq struct {
	LastMessage            *string         `json:"last_message_id"`
	Title                  string          `json:"title"`
	ID                     string          `json:"id"`
	Text                   string          `json:"text"`
	Value                  string          `json:"value"`
	Mode                   string          `json:"mode"`
	Model                  string          `json:"model"`
	Effort                 string          `json:"effort"`
	TaskID                 string          `json:"task_id"`
	Revision               int64           `json:"revision"`
	Status                 string          `json:"status"`
	Reason                 string          `json:"reason"`
	Body                   string          `json:"body"`
	Action                 string          `json:"action"`
	Path                   string          `json:"path"`
	Create                 bool            `json:"create"`
	Provider               string          `json:"provider"`
	Profile                string          `json:"profile"`
	BaseURL                string          `json:"base_url"`
	APIKey                 string          `json:"api_key"`
	Task                   taskInput       `json:"task"`
	PlanOnly               bool            `json:"plan_only"`
	ExpectedPlan           *bool           `json:"expected_plan"`
	SessionID              string          `json:"session_id"`
	SessionVersion         string          `json:"session_version"`
	OperationID            string          `json:"operation_id"`
	RunID                  string          `json:"run_id"`
	ProjectID              string          `json:"project_id"`
	NewProject             bool            `json:"new_project"`
	ExpectedTargetSHA      string          `json:"expected_target_sha"`
	ExpectedIntegrationSHA string          `json:"expected_integration_sha"`
	AcceptUnverified       bool            `json:"accept_unverified"`
	Index                  int             `json:"index"`
	SetID                  string          `json:"set_id"`
	Answers                json.RawMessage `json:"answers"`
}

type taskInput struct {
	Title            string   `json:"title"`
	Description      string   `json:"description"`
	Context          string   `json:"context"`
	Complexity       int      `json:"complexity"`
	Priority         int      `json:"priority"`
	Status           string   `json:"status"`
	Component        string   `json:"component"`
	Labels           []string `json:"labels"`
	Epic             string   `json:"epic"`
	DependsOn        []string `json:"depends_on"`
	WriteScope       []string `json:"write_scope"`
	Acceptance       []string `json:"acceptance"`
	Requirements     []string `json:"requirements"`
	Constraints      []string `json:"constraints"`
	Verification     []string `json:"verification"`
	OutOfScope       []string `json:"out_of_scope"`
	ComplexityReason string   `json:"complexity_reason"`
	Kind             string   `json:"kind"`
	ParentID         string   `json:"parent_id"`
}

func (s *Server) openWorkspace(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		Path    string `json:"path"`
		Create  bool   `json:"create"`
		NewOnly bool   `json:"new_only"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	path, err := filepath.Abs(expandHome(strings.TrimSpace(req.Path)))
	if err != nil || strings.TrimSpace(req.Path) == "" {
		httpError(w, fmt.Errorf("workspace path is required"), http.StatusBadRequest)
		return
	}
	if req.Create && req.NewOnly {
		if err := os.Mkdir(path, 0o755); err != nil {
			if os.IsExist(err) {
				err = fmt.Errorf("this folder already exists; choose a different name or open it instead")
			}
			httpError(w, err, http.StatusBadRequest)
			return
		}
	} else if req.Create {
		if err := os.MkdirAll(path, 0o755); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	} else if st, err := os.Stat(path); err != nil || !st.IsDir() {
		httpError(w, fmt.Errorf("workspace does not exist"), http.StatusBadRequest)
		return
	}
	if _, err := config.EnsureSeed(path); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	ws, err := s.open(r.Context(), path)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func workspaceID(path string) string {
	sum := sha1.Sum([]byte(path))
	return "ws_" + hex.EncodeToString(sum[:8])
}

func (s *Server) open(ctx context.Context, path string) (*workspace, error) {
	s.mu.Lock()
	for _, ws := range s.workspaces {
		if ws.Path == path {
			s.mu.Unlock()
			p := ws.App.Tracker().Project()
			s.registry.register(path, p.Name, p.Key)
			return ws, nil
		}
	}
	s.mu.Unlock()

	// app.New can perform disk and MCP setup. Do not hold the server lock while
	// opening one workspace, otherwise other workspaces cannot be served.
	a, err := app.New(ctx, path, "")
	if err != nil {
		return nil, err
	}
	ws := &workspace{ID: workspaceID(path), Path: path, App: a, agents: map[string]*AgentInfo{}}

	s.mu.Lock()
	for _, existing := range s.workspaces {
		if existing.Path == path {
			s.mu.Unlock()
			_ = a.Close()
			return existing, nil
		}
	}
	s.workspaces[ws.ID] = ws
	s.mu.Unlock()

	p := a.Tracker().Project()
	s.registry.register(path, p.Name, p.Key)
	s.journal.record(logEntry{Area: "Workspace", Message: "Workspace opened", Workspace: ws.ID})
	go func() {
		ch, unsub := a.Bus().Subscribe()
		defer unsub()
		for ev := range ch {
			ev.WorkspaceID = ws.ID
			ws.noteEvent(ev)
			s.journal.event(ev)
			s.trackAgent(ws, ev)
			s.global.Publish(ev)
		}
	}()
	return ws, nil
}

func (s *Server) get(id string) *workspace { s.mu.Lock(); defer s.mu.Unlock(); return s.workspaces[id] }

func (s *Server) statePayload(ws *workspace) map[string]any {
	st := ws.App.State()
	var models []string
	for _, p := range ws.App.Providers() {
		for _, m := range ws.App.ProviderModels(p) {
			models = append(models, p+"/"+m)
		}
	}
	sort.Strings(models)
	project := ws.App.Tracker().Project()
	binding := ws.App.Tracker().Binding()
	sessions, _ := ws.App.Sessions(context.Background())
	open, _ := ws.App.Tracker().CountOpen(context.Background())
	qcount, _ := ws.App.Questions().Count(context.Background())
	pendingQuestion, _ := ws.App.Questions().PendingForSession(context.Background(), st.Session.ID)
	agents := len(s.liveAgents(ws))
	p := map[string]any{
		"counters":  map[string]any{"board": open, "questions": qcount, "agents": agents},
		"workspace": map[string]any{"id": ws.ID, "slug": s.registry.slug(ws.Path), "path": ws.Path, "project": project, "project_binding": binding},
		"state":     stateDTO(st), "models": models, "providers": ws.App.Providers(),
		"sessions": sessions, "profile": ws.App.ProfileConfig(),
		"profile_name": ws.App.ProfileName(), "profiles": ws.App.ProfileNames(),
		"pending_question": pendingQuestion,
		"server":           map[string]any{"generation": s.generation},
		"resources":        ws.portfolio(),
	}
	if st.Session.Mode == domain.ModeConclave {
		svc := ws.App.Conclave()
		p["conclave"] = snapshotDTO(svc.Snapshot())
		p["reconcile"] = svc.Reconcile(context.Background())
	}
	return p
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) transcript(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	before := -1
	if raw := strings.TrimSpace(r.URL.Query().Get("before")); raw != "" {
		if _, err := fmt.Sscanf(raw, "%d", &before); err != nil || before < 0 {
			httpError(w, fmt.Errorf("invalid before cursor"), http.StatusBadRequest)
			return
		}
	}
	limit := 0
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		if _, err := fmt.Sscanf(raw, "%d", &limit); err != nil || limit < 1 {
			httpError(w, fmt.Errorf("invalid limit"), http.StatusBadRequest)
			return
		}
	}
	page, err := ws.App.Transcript(r.URL.Query().Get("session_id"), r.URL.Query().Get("mode"), before, limit)
	if err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	pageDTO := map[string]any{
		"session_id": page.SessionID, "mode": page.Mode, "messages": page.Messages,
		"offset": page.Offset, "total": page.Total, "has_older": page.HasOlder,
		"next_before": page.NextBefore, "last_message_id": page.LastMessageID,
	}
	writeJSON(w, http.StatusOK, pageDTO)
}

func (s *Server) postWorkspace(w http.ResponseWriter, r *http.Request) (*workspace, postReq, bool) {
	var req postReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return nil, req, false
	}
	ws := s.get(req.ID)
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return nil, req, false
	}
	return ws, req, true
}

func (s *Server) postChat(w http.ResponseWriter, r *http.Request) (*workspace, postReq, app.ConversationRef, bool) {
	ws, req, ok := s.postWorkspace(w, r)
	ref := app.ConversationRef{ID: req.SessionID, Mode: domain.Mode(req.Mode), PlanOnly: req.ExpectedPlan, LastMessage: req.LastMessage, SessionVersion: req.SessionVersion}
	if ok {
		if err := ws.App.CheckConversation(ref); err != nil {
			httpError(w, err, http.StatusConflict)
			return nil, req, ref, false
		}
	}
	return ws, req, ref, ok
}

func (s *Server) runWorkspaceTask(w http.ResponseWriter, ws *workspace, ref app.ConversationRef, fn func(context.Context) error) {
	ws.mu.Lock()
	if ws.cancel != nil {
		ws.mu.Unlock()
		httpError(w, fmt.Errorf("agent is busy"), http.StatusConflict)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
	ws.cancel = cancel
	ws.mu.Unlock()
	go func() {
		started := time.Now()
		defer cancel()
		var failure string
		entry := logEntry{Area: "Agent", Workspace: ws.ID, Session: ref.ID, Message: "Request completed"}
		if err := fn(ctx); err != nil {
			failure = err.Error()
			entry.Level, entry.Message = requestFailure(err)
		}
		entry.DurationMS = time.Since(started).Milliseconds()
		s.journal.record(entry)
		ws.mu.Lock()
		ws.cancel = nil
		ws.App.Bus().Publish(domain.Event{Type: "workspace.finished", SessionID: ref.ID, Text: failure, Time: time.Now()})
		ws.mu.Unlock()
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"ok": true})
}

func (s *Server) message(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST required", http.StatusMethodNotAllowed)
		return
	}
	ws, req, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if strings.TrimSpace(req.Text) == "" {
		httpError(w, fmt.Errorf("message is empty"), http.StatusBadRequest)
		return
	}
	st := ws.App.State()
	if ref.Check(st.Session) != nil {
		httpError(w, fmt.Errorf("active conversation changed; reopen your conversation before sending"), http.StatusConflict)
		return
	}
	if st.Busy {
		httpError(w, fmt.Errorf("agent is busy"), http.StatusConflict)
		return
	}
	s.journal.record(logEntry{Area: "Agent", Message: "Message submitted", Workspace: ws.ID, Session: st.Session.ID})
	ref.ID, ref.Mode = st.Session.ID, st.Session.Mode
	s.runWorkspaceTask(w, ws, ref, func(ctx context.Context) error { return ws.App.SendFor(ctx, req.Text, ref) })
}

func (s *Server) revert(w http.ResponseWriter, r *http.Request) {
	ws, req, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if err := ws.App.RevertFor(r.Context(), req.Index, ref); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) fork(w http.ResponseWriter, r *http.Request) {
	ws, req, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if err := ws.App.ForkFor(r.Context(), req.Index, ref); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) regenerate(w http.ResponseWriter, r *http.Request) {
	ws, req, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if ws.App.State().Busy {
		httpError(w, fmt.Errorf("agent is busy"), http.StatusConflict)
		return
	}
	s.runWorkspaceTask(w, ws, ref, func(ctx context.Context) error { return ws.App.RegenerateFor(ctx, req.Index, ref) })
}

func (s *Server) continueChat(w http.ResponseWriter, r *http.Request) {
	ws, _, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if ws.App.State().Busy {
		httpError(w, fmt.Errorf("agent is busy"), http.StatusConflict)
		return
	}
	s.runWorkspaceTask(w, ws, ref, func(ctx context.Context) error { return ws.App.ContinueFor(ctx, ref) })
}

func (s *Server) cancel(w http.ResponseWriter, r *http.Request) {
	ws, _, _, ok := s.postChat(w, r)
	if !ok {
		return
	}
	ws.mu.Lock()
	if ws.cancel != nil {
		ws.cancel()
	}
	ws.mu.Unlock()
	if ws.App.Conclave().Running() {
		_ = ws.App.Conclave().Pause()
		s.journal.record(logEntry{Area: "Team", Message: "Pause requested", Workspace: ws.ID})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) profile(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	if err := ws.App.SetProfile(req.Profile); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) model(w http.ResponseWriter, r *http.Request) {
	ws, req, target, ok := s.postChat(w, r)
	if !ok {
		return
	}
	ref := req.Model
	if req.Provider != "" && req.Value != "" {
		if err := ws.App.EnsureModel(req.Provider, req.Value, 128000, 8192); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		ref = req.Provider + "/" + req.Value
	}
	if err := ws.App.SetModelFor(ref, target); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) effort(w http.ResponseWriter, r *http.Request) {
	ws, req, target, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if err := ws.App.SetEffortFor(req.Effort, target); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) planOnly(w http.ResponseWriter, r *http.Request) {
	ws, req, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	if err := ws.App.SetPlanOnlyFor(req.PlanOnly, ref); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) newSession(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	var err error
	if req.Mode == "conclave" && req.SessionID != "" {
		err = ws.App.NewTeamDraft(r.Context(), req.SessionID)
	} else if req.Mode == "" {
		err = ws.App.NewConversation()
	} else {
		err = ws.App.OpenConversation(r.Context(), "", domain.Mode(req.Mode), true)
	}
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) renameSession(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	if err := ws.App.RenameSession(r.Context(), req.SessionID, req.Title); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) openSession(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	if err := ws.App.OpenConversation(r.Context(), req.SessionID, domain.Mode(req.Mode), false); err != nil {
		// A stale bookmark is a normal client state, not a console-level error.
		if strings.Contains(strings.ToLower(err.Error()), "not found") {
			writeJSON(w, http.StatusOK, map[string]any{"missing": true})
			return
		}
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	if err := ws.App.DeleteSession(r.Context(), req.SessionID); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) compact(w http.ResponseWriter, r *http.Request) {
	ws, _, ref, ok := s.postChat(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if err := ws.App.CompactFor(ctx, ref); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) conclaveAction(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	var err error
	svc := ws.App.Conclave()
	if req.RunID != "" && svc.Snapshot().Run.ID != req.RunID {
		httpError(w, fmt.Errorf("team run changed; reopen the correct team session"), http.StatusConflict)
		return
	}
	switch req.Action {
	case "approve":
		err = svc.Approve(context.Background())
	case "pause":
		err = svc.Pause()
	case "resume":
		err = svc.Resume(context.Background())
	case "cancel":
		err = svc.Cancel()
	case "retry_review":
		err = svc.RetryReview(context.Background())
	case "reverify":
		err = svc.Reverify(context.Background())
	default:
		err = fmt.Errorf("unknown action %q", req.Action)
	}
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) conclavePreview(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	svc := ws.App.Conclave()
	preview := svc.Preview(r.Context())
	if runID := strings.TrimSpace(r.URL.Query().Get("run_id")); runID != "" && preview.RunID != runID {
		httpError(w, fmt.Errorf("team run changed; refresh the correct team session"), http.StatusConflict)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace_id": ws.ID, "preview": preview})
}

func (s *Server) conclaveApply(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	svc := ws.App.Conclave()
	err := svc.Apply(r.Context(), conclave.ApplyRequest{
		RunID: req.RunID, ExpectedTargetSHA: req.ExpectedTargetSHA, ExpectedIntegrationSHA: req.ExpectedIntegrationSHA,
		AcceptUnverified: req.AcceptUnverified,
	})
	if err != nil {
		status := http.StatusBadRequest
		if strings.Contains(err.Error(), "changed since") || strings.Contains(err.Error(), "Team run changed") {
			status = http.StatusConflict
		}
		httpError(w, err, status)
		return
	}
	payload := s.statePayload(ws)
	payload["preview"] = svc.Preview(r.Context())
	writeJSON(w, http.StatusOK, payload)
}

func (s *Server) providerModels(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	models, err := ws.App.FetchModels(ctx, req.Provider)
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) configGet(w http.ResponseWriter, r *http.Request) {
	cfg, err := config.LoadGlobalRaw()
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	providers := map[string]any{}
	for name, p := range cfg.Providers {
		models := map[string]any{}
		for id, m := range p.Models {
			model := map[string]any{"context": m.Context, "max_output": m.MaxOutput, "tools": m.Capabilities.Tools, "reasoning": m.Capabilities.Reasoning, "effort": m.Capabilities.Effort}
			if m.Capabilities.Effort {
				levels := map[string]string{}
				for _, level := range []string{"low", "medium", "high", "ultra"} {
					levels[level] = llm.ProviderEffort(level, m.EffortMap)
				}
				model["effort_levels"] = levels
			}
			models[id] = model
		}
		expandedKey := os.ExpandEnv(p.APIKey)
		providers[name] = map[string]any{
			"name": name, "base_url": p.BaseURL, "auth": p.Auth, "max_parallel": p.MaxParallel,
			"has_key": expandedKey != "", "masked_key": config.MaskKey(expandedKey),
			"key_configured": p.APIKey != "", "has_headers": len(p.Headers) > 0, "models": models,
		}
	}
	profiles := map[string]config.Profile{}
	for name := range cfg.Profiles {
		if p, err := cfg.Profile(name); err == nil {
			profiles[name] = p
		}
	}
	globalProfiles := make([]string, 0, len(profiles))
	for name := range profiles {
		globalProfiles = append(globalProfiles, name)
	}
	sort.Strings(globalProfiles)
	var workspaceOverrides []string
	originals := map[string]config.Profile{}
	permissions := cfg.PermissionSettings()
	if id := r.URL.Query().Get("id"); id != "" {
		ws := s.get(id)
		if ws == nil {
			httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
			return
		}
		effective, err := config.Load(ws.Path)
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		permissions = effective.PermissionSettings()
		workspaceOverrides = config.WorkspaceProfileOverrides(ws.Path)
		for _, name := range workspaceOverrides {
			if original, ok := profiles[name]; ok {
				originals[name] = original
			}
		}
		profiles = map[string]config.Profile{}
		for name := range effective.Profiles {
			if p, err := effective.Profile(name); err == nil {
				profiles[name] = p
			}
		}
	}
	if workspaceOverrides == nil {
		workspaceOverrides = []string{}
	}
	chatgpt := llm.CurrentChatGPTStatus()
	s.openaiMu.Lock()
	openaiPending := s.pending
	openaiErr := s.openaiErr
	s.openaiMu.Unlock()
	mcpServers := map[string]any{}
	for name, srv := range cfg.MCP {
		enabled := true
		if srv.Enabled != nil {
			enabled = *srv.Enabled
		}
		typ := strings.ToLower(strings.TrimSpace(srv.Type))
		switch typ {
		case "http", "remote", "sse":
			typ = "http"
		default:
			typ = "stdio"
		}
		mcpServers[name] = map[string]any{
			"name": name, "type": typ, "url": srv.URL, "command": srv.Command,
			"headers": srv.Headers, "environment": srv.Env, "enabled": enabled,
		}
	}
	searchKey := os.ExpandEnv(cfg.Search.APIKey)
	writeJSON(w, http.StatusOK, map[string]any{
		"providers": providers, "default_profile": cfg.DefaultProfile, "profiles": profiles,
		"global_profiles": globalProfiles, "workspace_overrides": workspaceOverrides, "profile_originals": originals,
		"permissions": permissions,
		"mcp":         mcpServers,
		"search": map[string]any{
			"provider": cfg.Search.Provider, "base_url": cfg.Search.BaseURL,
			"max_results": cfg.Search.MaxResults, "has_key": searchKey != "",
			"masked_key": config.MaskKey(searchKey), "key_configured": cfg.Search.APIKey != "",
		},
		"server": map[string]any{"address": cfg.Server.Address},
		"chatgpt": map[string]any{
			"authenticated": chatgpt.Authenticated, "email": chatgpt.Email,
			"subject": chatgpt.Subject, "plan_usage": chatgpt.PlanUsage,
			"expires_at": chatgpt.ExpiresAt, "pending": openaiPending, "error": openaiErr,
		},
	})
}

func (s *Server) configDefaultProfile(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Profile string `json:"profile"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := config.SetGlobalDefaultProfile(req.Profile); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

func (s *Server) configServer(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Address string `json:"address"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := config.SetGlobalServerAddress(req.Address); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) configMCP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		if err := config.DeleteGlobalMCP(r.URL.Query().Get("name")); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, s.reloadResult())
		return
	}
	var req struct {
		Name    string            `json:"name"`
		Type    string            `json:"type"`
		URL     string            `json:"url"`
		Command []string          `json:"command"`
		Headers map[string]string `json:"headers"`
		Env     map[string]string `json:"environment"`
		Enabled *bool             `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := config.UpsertGlobalMCP(req.Name, config.MCPServer{
		Type: req.Type, URL: req.URL, Command: req.Command, Headers: req.Headers, Env: req.Env, Enabled: req.Enabled,
	}); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

func (s *Server) configSearch(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		if err := config.ClearGlobalSearchKey(); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, s.reloadResult())
		return
	}
	var req struct {
		Provider   string `json:"provider"`
		APIKey     string `json:"api_key"`
		BaseURL    string `json:"base_url"`
		MaxResults int    `json:"max_results"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := config.SetGlobalSearch(config.SearchConfig{
		Provider: req.Provider, APIKey: req.APIKey, BaseURL: req.BaseURL, MaxResults: req.MaxResults,
	}); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

// A workspace override may be the only reference to a global model.
func (s *Server) checkOpenProfiles(provider, model string) error {
	s.mu.Lock()
	paths := make([]string, 0, len(s.workspaces))
	for _, ws := range s.workspaces {
		paths = append(paths, ws.Path)
	}
	s.mu.Unlock()
	for _, path := range paths {
		cfg, err := config.Load(path)
		if err != nil {
			return err
		}
		if err := cfg.CheckModelRemoval(provider, model); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
	}
	return nil
}

func (s *Server) configProvider(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		name := r.URL.Query().Get("name")
		if err := s.checkOpenProfiles(name, ""); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		if err := config.DeleteGlobalProvider(name); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, s.reloadResult())
		return
	}
	var req struct {
		Name        string `json:"name"`
		BaseURL     string `json:"base_url"`
		APIKey      string `json:"api_key"`
		Auth        string `json:"auth"`
		MaxParallel int    `json:"max_parallel"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if req.MaxParallel < 0 {
		httpError(w, fmt.Errorf("concurrent requests cannot be negative"), http.StatusBadRequest)
		return
	}
	if err := config.UpsertGlobalProvider(req.Name, config.Provider{BaseURL: req.BaseURL, APIKey: req.APIKey, Auth: req.Auth, MaxParallel: req.MaxParallel}); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

func (s *Server) configKey(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
		APIKey   string `json:"api_key"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := config.SetGlobalKey(req.Provider, req.APIKey); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

func (s *Server) configModel(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		provider, model := r.URL.Query().Get("provider"), r.URL.Query().Get("model")
		if err := s.checkOpenProfiles(provider, model); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		if err := config.DeleteGlobalModel(provider, model); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, s.reloadResult())
		return
	}
	var req struct {
		Provider  string `json:"provider"`
		Model     string `json:"model"`
		Context   int    `json:"context"`
		MaxOutput int    `json:"max_output"`
		Tools     bool   `json:"tools"`
		Reasoning bool   `json:"reasoning"`
		Effort    bool   `json:"effort_cap"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if req.Context <= 0 {
		req.Context = 128000
	}
	if req.MaxOutput <= 0 {
		req.MaxOutput = 8192
	}
	if err := config.UpsertGlobalModel(req.Provider, req.Model, config.Model{Context: req.Context, MaxOutput: req.MaxOutput, Capabilities: config.Capabilities{Tools: req.Tools, Reasoning: req.Reasoning, Effort: req.Effort}}); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

func (s *Server) configProfile(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		name := r.URL.Query().Get("name")
		if wsID := r.URL.Query().Get("id"); wsID != "" {
			ws := s.get(wsID)
			if ws == nil {
				httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
				return
			}
			if err := config.DeleteWorkspaceProfile(ws.Path, name); err != nil {
				httpError(w, err, http.StatusBadRequest)
				return
			}
		} else if err := config.DeleteGlobalProfile(name); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, s.reloadResult())
		return
	}
	var req struct {
		Name        string         `json:"name"`
		Profile     config.Profile `json:"profile"`
		WorkspaceID string         `json:"workspace_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if req.WorkspaceID != "" {
		ws := s.get(req.WorkspaceID)
		if ws == nil {
			httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
			return
		}
		cfg, err := config.Load(ws.Path)
		if err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		if err := cfg.ValidateProfile(req.Name, req.Profile); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		if err := config.UpsertWorkspaceProfile(ws.Path, req.Name, req.Profile); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, s.reloadResult())
		return
	}
	cfg, err := config.LoadGlobalOnly()
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if err := cfg.ValidateProfile(req.Name, req.Profile); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if err := config.UpsertGlobalProfile(req.Name, req.Profile); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.reloadResult())
}

func (s *Server) configTest(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Provider string `json:"provider"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	cfg, err := config.LoadGlobalOnly()
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	p, ok := cfg.Providers[req.Provider]
	if !ok {
		httpError(w, fmt.Errorf("provider %q not found", req.Provider), http.StatusNotFound)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 35*time.Second)
	defer cancel()
	models, err := llm.ListModels(ctx, p)
	if err != nil {
		httpError(w, err, http.StatusBadGateway)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models})
}

func (s *Server) reloadAll() []string {
	s.mu.Lock()
	list := make([]*workspace, 0, len(s.workspaces))
	for _, ws := range s.workspaces {
		list = append(list, ws)
	}
	s.mu.Unlock()
	var warnings []string
	for _, ws := range list {
		if err := ws.App.ReloadConfig(); err != nil {
			msg := fmt.Sprintf("%s: %v", ws.Path, err)
			warnings = append(warnings, msg)
			s.journal.record(logEntry{Level: "warning", Area: "Settings", Message: "Saved settings could not be applied", Workspace: ws.ID})
		} else {
			s.journal.record(logEntry{Area: "Settings", Message: "Configuration reloaded", Workspace: ws.ID})
		}
	}
	return warnings
}

func (s *Server) reloadResult() map[string]any {
	return map[string]any{"ok": true, "warnings": s.reloadAll()}
}

func (s *Server) questionsList(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		ws := s.get(r.URL.Query().Get("id"))
		if ws == nil {
			httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
			return
		}
		if err := ws.App.Questions().Delete(r.Context(), r.URL.Query().Get("set_id")); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	sets, err := ws.App.Questions().ListAutonomous(r.Context(), r.URL.Query().Get("status"))
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if sets == nil {
		sets = []questions.Set{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"questions": sets, "revision": ws.portfolio()["questions"]})
}

func (s *Server) questionsAnswer(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	answers := map[string]questions.Question{}
	if err := json.Unmarshal(req.Answers, &answers); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	set, err := ws.App.Questions().Answer(r.Context(), req.SetID, answers, "human")
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	if svc := ws.App.Conclave(); svc != nil {
		_ = svc.Wake(r.Context())
	}
	writeJSON(w, http.StatusOK, set)
}

func (s *Server) usageView(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	if taskID := r.URL.Query().Get("task"); taskID != "" {
		models, err := ws.App.Usage().ByTask(r.Context(), taskID)
		if err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}
	var since time.Time
	switch r.URL.Query().Get("days") {
	case "":
	case "1", "7", "30":
		days, _ := strconv.Atoi(r.URL.Query().Get("days"))
		since = time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	default:
		httpError(w, fmt.Errorf("unsupported usage period"), http.StatusBadRequest)
		return
	}
	if r.URL.Query().Get("group") == "runs" {
		runs, err := ws.App.Usage().ByRun(r.Context())
		if err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		selected := make([]usage.RunAgg, 0, len(runs))
		for _, run := range runs {
			if !run.StartedAt.Before(since) {
				selected = append(selected, run)
			}
		}
		titles, _ := ws.App.SessionTitles(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"runs": selected, "titles": titles, "revision": ws.portfolio()["usage"]})
		return
	}
	if r.URL.Query().Get("group") == "sessions" {
		sessions, err := ws.App.Usage().BySessionSince(r.Context(), since)
		if err != nil {
			httpError(w, err, http.StatusInternalServerError)
			return
		}
		if sessions == nil {
			sessions = []usage.SessionAgg{}
		}
		titles, _ := ws.App.SessionTitles(r.Context())
		if titles == nil {
			titles = map[string]string{}
		}
		writeJSON(w, http.StatusOK, map[string]any{"sessions": sessions, "titles": titles, "revision": ws.portfolio()["usage"]})
		return
	}
	models, err := ws.App.Usage().ByModelSince(r.Context(), since)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if models == nil {
		models = []usage.ModelAgg{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"models": models, "revision": ws.portfolio()["usage"]})
}

func (s *Server) usageExport(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	data, err := ws.App.Usage().ExportJSON(r.Context())
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="conclave-metrics.json"`)
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

func (s *Server) board(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	tasks, err := ws.App.Tracker().List(r.Context(), tracker.Filter{Limit: 500})
	if tasks == nil {
		tasks = []tracker.Task{}
	}
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	runs, err := ws.App.BoardRuns(r.Context())
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"project": ws.App.Tracker().Project(), "project_binding": ws.App.Tracker().Binding(),
		"tasks": summarizeBoardTasks(tasks), "queue": ws.App.Queue().Status(), "team_runs": runs,
		"revision": ws.portfolio()["board"],
	})
}

func (s *Server) bindProject(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	if err := ws.App.BindProject(r.Context(), req.ProjectID, req.NewProject); err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, s.statePayload(ws))
}

func (s *Server) boardRun(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	runID := strings.TrimSpace(r.URL.Query().Get("run_id"))
	if runID == "" {
		httpError(w, fmt.Errorf("run_id is required"), http.StatusBadRequest)
		return
	}
	run, err := ws.App.Run(r.Context(), runID)
	if err != nil {
		httpError(w, fmt.Errorf("run %s not found", runID), http.StatusNotFound)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"workspace_id": ws.ID,
		"run":          domain.SummarizeRun(run),
	})
}

func (s *Server) boardTask(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodDelete {
		ws := s.get(r.URL.Query().Get("id"))
		if ws == nil {
			httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
			return
		}
		if err := ws.App.Tracker().Delete(r.Context(), r.URL.Query().Get("task")); err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true})
		return
	}
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	in := tracker.CreateInput{Title: req.Task.Title, Description: req.Task.Description, Context: req.Task.Context, Complexity: req.Task.Complexity, Priority: req.Task.Priority, Status: tracker.TaskStatus(req.Task.Status), Component: req.Task.Component, Labels: req.Task.Labels, Epic: req.Task.Epic, DependsOn: req.Task.DependsOn, WriteScope: req.Task.WriteScope, Acceptance: req.Task.Acceptance, Requirements: req.Task.Requirements, Constraints: req.Task.Constraints, Verification: req.Task.Verification, OutOfScope: req.Task.OutOfScope, ComplexityReason: req.Task.ComplexityReason, Kind: req.Task.Kind, ParentID: req.Task.ParentID, CreatedBy: "user", OriginSessionID: ws.App.ActiveSessionID()}
	var task *tracker.Task
	var err error
	if req.TaskID == "" {
		task, err = ws.App.Tracker().Create(r.Context(), in, "user")
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	} else {
		if req.Revision == 0 {
			httpError(w, fmt.Errorf("revision is required to update a task"), http.StatusBadRequest)
			return
		}
		current, getErr := ws.App.Tracker().Get(r.Context(), req.TaskID)
		if getErr != nil {
			httpError(w, getErr, http.StatusNotFound)
			return
		}
		if current.Revision != req.Revision {
			httpError(w, tracker.ErrConflict, http.StatusConflict)
			return
		}
		task, err = ws.App.Tracker().Update(r.Context(), req.TaskID, in, "user")
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) boardTransition(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	task, err := ws.App.Tracker().TransitionAt(r.Context(), req.TaskID, req.Revision, tracker.TaskStatus(req.Status), "user", req.Reason)
	if err == tracker.ErrConflict {
		httpError(w, err, http.StatusConflict)
		return
	}
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, task)
}

func (s *Server) boardComment(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	c, err := ws.App.Tracker().AddComment(r.Context(), req.TaskID, "user", req.Body)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (s *Server) boardTaskDetail(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	task, err := ws.App.Tracker().Get(r.Context(), r.URL.Query().Get("task"))
	if err != nil {
		httpError(w, err, http.StatusNotFound)
		return
	}
	comments, err := ws.App.Tracker().Comments(r.Context(), task.ID)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	events, err := ws.App.Tracker().Events(r.Context(), task.ID)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	attempts, err := ws.App.Tracker().Attempts(r.Context(), task.ID)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	results, err := ws.App.Tracker().Results(r.Context(), task.ID)
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if comments == nil {
		comments = []tracker.Comment{}
	}
	if events == nil {
		events = []tracker.Event{}
	}
	if attempts == nil {
		attempts = []tracker.Attempt{}
	}
	if results == nil {
		results = []tracker.Result{}
	}
	activeBlockers := []tracker.Blocker{}
	blockerHistory := []tracker.Blocker{}
	for _, blocker := range task.Blockers {
		if blocker.ResolvedAt == nil {
			activeBlockers = append(activeBlockers, blocker)
		} else {
			blockerHistory = append(blockerHistory, blocker)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"task": task, "active_blockers": activeBlockers, "blocker_history": blockerHistory,
		"comments": comments, "events": events, "attempts": attempts, "results": results,
	})
}

func (s *Server) boardTaskLogs(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		httpError(w, fmt.Errorf("workspace not found"), http.StatusNotFound)
		return
	}
	taskID := strings.TrimSpace(r.URL.Query().Get("task"))
	if taskID == "" {
		httpError(w, fmt.Errorf("task is required"), http.StatusBadRequest)
		return
	}
	logs, err := ws.App.Tracker().Logs(r.Context(), taskID, r.URL.Query().Get("attempt"))
	if err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	if logs == nil {
		logs = []tracker.LogEntry{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"logs": logs})
}

func (s *Server) boardQueue(w http.ResponseWriter, r *http.Request) {
	ws, req, ok := s.postWorkspace(w, r)
	if !ok {
		return
	}
	switch req.Action {
	case "start":
		var err error
		if snap := ws.App.Conclave().Snapshot(); snap.Run != nil && snap.Run.Phase == domain.RunPaused {
			err = ws.App.Conclave().Resume(context.Background())
		} else {
			err = ws.App.StartQueue(context.Background())
		}
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
	case "pause":
		ws.App.PauseQueue()
	default:
		httpError(w, fmt.Errorf("unknown queue action %q", req.Action), http.StatusBadRequest)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"queue": ws.App.Queue().Status()})
}

func (s *Server) globalWebsocket(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	events, unsub := s.global.Subscribe()
	defer unsub()
	ctx := conn.CloseRead(r.Context())
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			b, _ := json.Marshal(ev)
			if err := conn.Write(context.Background(), websocket.MessageText, b); err != nil {
				return
			}
		}
	}
}

func (s *Server) websocket(w http.ResponseWriter, r *http.Request) {
	ws := s.get(r.URL.Query().Get("id"))
	if ws == nil {
		http.Error(w, "workspace not found", http.StatusNotFound)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"*"}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	events, unsub := ws.App.Bus().Subscribe()
	defer unsub()
	ctx := conn.CloseRead(r.Context())
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-events:
			if !ok {
				return
			}
			ev.WorkspaceID = ws.ID
			b, _ := json.Marshal(ev)
			if err := conn.Write(context.Background(), websocket.MessageText, b); err != nil {
				return
			}
		}
	}
}

func (s *Server) fsList(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Query().Get("path")
	if path == "" {
		path, _ = os.UserHomeDir()
	}
	path = expandHome(path)
	abs, err := filepath.Abs(path)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	entries, err := os.ReadDir(abs)
	if err != nil {
		httpError(w, err, http.StatusBadRequest)
		return
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Strings(dirs)
	writeJSON(w, http.StatusOK, map[string]any{"path": abs, "parent": filepath.Dir(abs), "dirs": dirs})
}

func (s *Server) deleteWorkspace(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		http.Error(w, "DELETE required", http.StatusMethodNotAllowed)
		return
	}
	ident := r.URL.Query().Get("id")
	ws := s.get(ident)
	if ws == nil {
		s.mu.Lock()
		for _, candidate := range s.workspaces {
			if candidate.Path == ident {
				ws = candidate
				break
			}
		}
		s.mu.Unlock()
	}
	if ws == nil {
		for _, rec := range s.registry.list() {
			if workspaceID(rec.Path) == ident {
				ident = rec.Path
				break
			}
		}
		s.registry.remove(ident)
		s.journal.record(logEntry{Area: "Workspace", Message: "Workspace removed from recent projects", Workspace: workspaceID(ident)})
		writeJSON(w, http.StatusOK, map[string]any{"forgotten": true})
		return
	}
	if s.workspaceActive(ws) {
		httpError(w, fmt.Errorf("workspace is active; stop agents and queue before forgetting it"), http.StatusConflict)
		return
	}
	s.mu.Lock()
	delete(s.workspaces, ws.ID)
	s.mu.Unlock()
	_ = ws.App.Close()
	s.registry.remove(ws.Path)
	s.journal.record(logEntry{Area: "Workspace", Message: "Workspace removed from recent projects", Workspace: ws.ID})
	writeJSON(w, http.StatusOK, map[string]any{"forgotten": true})
}

func (s *Server) workspacesList(w http.ResponseWriter, r *http.Request) {
	records := s.registry.list()
	s.mu.Lock()
	byPath := map[string]*workspace{}
	for _, ws := range s.workspaces {
		byPath[ws.Path] = ws
	}
	s.mu.Unlock()
	out := make([]map[string]any, 0, len(records))
	for _, rec := range records {
		item := map[string]any{"path": rec.Path, "name": rec.Name, "key": rec.Key, "last_opened": rec.LastOpened, "exists": rec.Exists, "active": false, "state": "idle", "running_agents": 0, "open_tasks": 0, "pending_questions": 0}
		item["id"] = workspaceID(rec.Path)
		item["slug"] = rec.Slug
		item["can_trash"] = s.trash != nil
		item["folder_protection"] = folderProtection(rec.Path)
		if ws := byPath[rec.Path]; ws != nil {
			st := ws.App.State()
			open, _ := ws.App.Tracker().CountOpen(context.Background())
			q, _ := ws.App.Questions().Count(context.Background())
			queue := ws.App.Queue().Status()
			active := st.Busy || queue.Running || queue.Active > 0 || (ws.App.Conclave() != nil && ws.App.Conclave().Running())
			state := "idle"
			if active {
				state = "active"
			} else if q > 0 {
				state = "waiting"
			}
			agents := len(s.liveAgents(ws))
			item["active"], item["state"], item["running_agents"], item["open_tasks"], item["pending_questions"] = active, state, agents, open, q
		}
		out = append(out, item)
	}
	sort.SliceStable(out, func(i, j int) bool {
		rank := func(x map[string]any) int {
			if x["active"] == true {
				return 0
			}
			if x["state"] == "waiting" {
				return 1
			}
			return 2
		}
		if rank(out[i]) != rank(out[j]) {
			return rank(out[i]) < rank(out[j])
		}
		ti, _ := out[i]["last_opened"].(time.Time)
		tj, _ := out[j]["last_opened"].(time.Time)
		return ti.After(tj)
	})
	writeJSON(w, http.StatusOK, map[string]any{"workspaces": out})
}

func (s *Server) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func httpError(w http.ResponseWriter, err error, status int) {
	writeJSON(w, status, map[string]any{"error": err.Error()})
}
func execCommand(name string, args ...string) error { return exec.Command(name, args...).Run() }

func expandHome(path string) string {
	if path == "~" || strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, _ := os.UserHomeDir()
		return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(path[1:], "/"), `\`))
	}
	return path
}

func spaHandler() http.Handler {
	sub, err := fs.Sub(embedded, "dist")
	if err != nil {
		return http.NotFoundHandler()
	}
	files := http.FileServer(http.FS(sub))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := strings.TrimPrefix(r.URL.Path, "/")
		if path == "" {
			path = "index.html"
		}
		if _, err := fs.Stat(sub, path); err != nil {
			r.URL.Path = "/"
		}
		files.ServeHTTP(w, r)
	})
}

var _ = app.App{}
