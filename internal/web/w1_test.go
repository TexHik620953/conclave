package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/tracker"
)

func openTestWorkspace(t *testing.T) (*Server, *workspace) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	project := filepath.Join(root, "W1 Project")
	if _, err := config.EnsureSeed(project); err != nil {
		t.Fatal(err)
	}
	s := NewServer()
	t.Cleanup(func() {
		for _, ws := range s.workspaces {
			_ = ws.App.Close()
		}
		s.global.Close()
	})
	body, _ := json.Marshal(map[string]any{"path": project})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspace/open", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("open workspace: %d %s", w.Code, w.Body)
	}
	var opened struct {
		Workspace struct {
			ID string `json:"id"`
		} `json:"workspace"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	ws := s.get(opened.Workspace.ID)
	if ws == nil {
		t.Fatal("workspace missing")
	}
	return s, ws
}

func TestIdempotentCommandReplaysAndRejectsReuse(t *testing.T) {
	s, ws := openTestWorkspace(t)
	task, err := ws.App.Tracker().Create(t.Context(), tracker.CreateInput{
		Title: "Idempotent transition", Complexity: 1, Priority: 3, Status: tracker.StatusBacklog, CreatedBy: "user",
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{
		"id": ws.ID, "task_id": task.ID, "status": "ready", "revision": task.Revision, "operation_id": "op-transition-1",
	}
	raw, _ := json.Marshal(body)
	handler := s.Handler()
	first := httptest.NewRecorder()
	handler.ServeHTTP(first, httptest.NewRequest(http.MethodPost, "/api/board/transition", bytes.NewReader(raw)))
	if first.Code != http.StatusOK {
		t.Fatalf("first transition: %d %s", first.Code, first.Body)
	}
	after, err := ws.App.Tracker().Get(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	second := httptest.NewRecorder()
	handler.ServeHTTP(second, httptest.NewRequest(http.MethodPost, "/api/board/transition", bytes.NewReader(raw)))
	if second.Code != http.StatusOK || second.Header().Get("Idempotent-Replay") != "true" {
		t.Fatalf("replay: %d header=%q body=%s", second.Code, second.Header().Get("Idempotent-Replay"), second.Body)
	}
	if !bytes.Equal(first.Body.Bytes(), second.Body.Bytes()) {
		t.Fatalf("replay body differs:\n%s\n%s", first.Body, second.Body)
	}
	again, err := ws.App.Tracker().Get(t.Context(), task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.Revision != after.Revision || again.Status != tracker.StatusReady {
		t.Fatalf("command executed twice: before=%+v after=%+v", after, again)
	}
	// Reusing the same operation_id for another command is a conflict.
	otherBody, _ := json.Marshal(map[string]any{
		"id": ws.ID, "task_id": task.ID, "body": "hello", "operation_id": "op-transition-1",
	})
	conflict := httptest.NewRecorder()
	handler.ServeHTTP(conflict, httptest.NewRequest(http.MethodPost, "/api/board/comment", bytes.NewReader(otherBody)))
	if conflict.Code != http.StatusConflict || !strings.Contains(conflict.Body.String(), "already used") {
		t.Fatalf("reused operation_id: %d %s", conflict.Code, conflict.Body)
	}
	missingOp, _ := json.Marshal(map[string]any{"id": ws.ID, "task_id": task.ID, "body": "no operation id"})
	missing := httptest.NewRecorder()
	handler.ServeHTTP(missing, httptest.NewRequest(http.MethodPost, "/api/board/comment", bytes.NewReader(missingOp)))
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "operation_id is required") {
		t.Fatalf("missing operation_id: %d %s", missing.Code, missing.Body)
	}
	// Updating a task requires the current revision and returns 409 on stale data.
	update := map[string]any{
		"id": ws.ID, "task_id": task.ID, "revision": after.Revision, "operation_id": "op-task-update-1",
		"task": map[string]any{"title": "Updated idempotently", "complexity": 1, "priority": 3},
	}
	updateRaw, _ := json.Marshal(update)
	updated := httptest.NewRecorder()
	handler.ServeHTTP(updated, httptest.NewRequest(http.MethodPost, "/api/board/task", bytes.NewReader(updateRaw)))
	if updated.Code != http.StatusOK {
		t.Fatalf("task update: %d %s", updated.Code, updated.Body)
	}
	staleUpdate := map[string]any{
		"id": ws.ID, "task_id": task.ID, "revision": after.Revision, "operation_id": "op-task-update-2",
		"task": map[string]any{"title": "Stale update", "complexity": 1, "priority": 3},
	}
	staleRaw, _ := json.Marshal(staleUpdate)
	conflictUpdate := httptest.NewRecorder()
	handler.ServeHTTP(conflictUpdate, httptest.NewRequest(http.MethodPost, "/api/board/task", bytes.NewReader(staleRaw)))
	if conflictUpdate.Code != http.StatusConflict {
		t.Fatalf("stale task update: %d %s", conflictUpdate.Code, conflictUpdate.Body)
	}
}

func TestSessionVersionGuardsCommandsAndIsReturnedInState(t *testing.T) {
	s, ws := openTestWorkspace(t)
	handler := s.Handler()
	state := httptest.NewRecorder()
	handler.ServeHTTP(state, httptest.NewRequest(http.MethodGet, "/api/state?id="+ws.ID, nil))
	if state.Code != http.StatusOK {
		t.Fatalf("state: %d %s", state.Code, state.Body)
	}
	var payload struct {
		State struct {
			Session struct {
				ID      string `json:"id"`
				Mode    string `json:"mode"`
				Version string `json:"session_version"`
			} `json:"session"`
		} `json:"state"`
	}
	if err := json.Unmarshal(state.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.State.Session.ID == "" || payload.State.Session.Version == "" {
		t.Fatalf("state session version missing: %+v", payload.State.Session)
	}
	post := func(version string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(map[string]any{
			"id": ws.ID, "session_id": payload.State.Session.ID, "mode": payload.State.Session.Mode,
			"session_version": version, "plan_only": true, "operation_id": "op-plan-" + version,
		})
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/plan-only", bytes.NewReader(raw)))
		return w
	}
	stale := post("stale-version")
	if stale.Code != http.StatusConflict || !strings.Contains(stale.Body.String(), "updated elsewhere") {
		t.Fatalf("stale session version: %d %s", stale.Code, stale.Body)
	}
	fresh := post(payload.State.Session.Version)
	if fresh.Code != http.StatusOK {
		t.Fatalf("current session version: %d %s", fresh.Code, fresh.Body)
	}
}
