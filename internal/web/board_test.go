package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/texhik/conclave/internal/tracker"
)

func TestBoardHandlers(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	s := NewServer()
	defer func() {
		for _, ws := range s.workspaces {
			_ = ws.App.Close()
		}
		s.global.Close()
	}()

	path := filepath.Join(root, "board")
	openBody, _ := json.Marshal(map[string]any{"path": path, "create": true})
	w := httptest.NewRecorder()
	s.openWorkspace(w, httptest.NewRequest(http.MethodPost, "/api/workspace/open", bytes.NewReader(openBody)))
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
		t.Fatal("opened workspace is missing")
	}
	task, err := ws.App.Tracker().Create(t.Context(), tracker.CreateInput{
		Title: "Empty arrays", Complexity: 2, Priority: 3, Status: tracker.StatusBacklog, CreatedBy: "user",
	}, "user")
	if err != nil {
		t.Fatal(err)
	}

	w = httptest.NewRecorder()
	s.boardTaskDetail(w, httptest.NewRequest(http.MethodGet, "/api/board/task/detail?id="+ws.ID+"&task="+task.ID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("detail: %d %s", w.Code, w.Body)
	}
	var detail map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &detail); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"comments", "attempts", "results"} {
		if string(detail[key]) != "[]" {
			t.Fatalf("%s = %s, want []", key, detail[key])
		}
	}
	if !bytes.HasPrefix(detail["events"], []byte("[")) {
		t.Fatalf("events = %s, want JSON array", detail["events"])
	}

	w = httptest.NewRecorder()
	s.boardTaskLogs(w, httptest.NewRequest(http.MethodGet, "/api/board/task/logs?id="+ws.ID, nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("logs without task: %d %s", w.Code, w.Body)
	}

	queueBody, _ := json.Marshal(map[string]any{"id": ws.ID, "action": "bogus"})
	w = httptest.NewRecorder()
	s.boardQueue(w, httptest.NewRequest(http.MethodPost, "/api/board/queue", bytes.NewReader(queueBody)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid queue action: %d %s", w.Code, w.Body)
	}

	createBody, _ := json.Marshal(map[string]any{
		"id": ws.ID,
		"task": map[string]any{
			"title": "Bogus", "complexity": 2, "priority": 3, "status": "bogus",
		},
	})
	w = httptest.NewRecorder()
	s.boardTask(w, httptest.NewRequest(http.MethodPost, "/api/board/task", bytes.NewReader(createBody)))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("invalid task status: %d %s", w.Code, w.Body)
	}
}
