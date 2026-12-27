package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/texhik/conclave/internal/questions"
	"github.com/texhik/conclave/internal/tracker"
)

func TestBoardHandlers(t *testing.T) {
	s, ws := openTestWorkspace(t)
	tr := ws.App.Tracker()
	task, err := tr.Create(t.Context(), tracker.CreateInput{
		Title: "Empty arrays", Complexity: 2, Priority: 3, Status: tracker.StatusBacklog, CreatedBy: "user",
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if len(task.AllowedTransitions) != 2 || task.AllowedTransitions[0] != tracker.StatusReady || task.AllowedTransitions[1] != tracker.StatusCancelled {
		t.Fatalf("allowed transitions = %v", task.AllowedTransitions)
	}
	if _, err := tr.Transition(t.Context(), task.ID, tracker.StatusReady, "user"); err != nil {
		t.Fatal(err)
	}
	// Add one resolved dependency and one active question to verify the split.
	dep, err := tr.Create(t.Context(), tracker.CreateInput{Title: "dependency", Complexity: 1, Priority: 3, Status: tracker.StatusReady, CreatedBy: "user"}, "user")
	if err != nil {
		t.Fatal(err)
	}
	if err := tr.SetDependencies(t.Context(), task.ID, []string{dep.ID}, "user"); err != nil {
		t.Fatal(err)
	}
	finishTestTask(t, tr, dep.ID)
	if err := tr.RefreshDependencyBlockers(t.Context(), task.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := ws.App.Questions().Create(t.Context(), questions.Set{
		TaskID: task.ID, Title: "Need answer",
		Questions: []questions.Question{{ID: "q1", Text: "Continue?", Type: "text"}},
	}, true); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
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
	for _, key := range []string{"active_blockers", "blocker_history"} {
		if !bytes.HasPrefix(detail[key], []byte("[")) {
			t.Fatalf("%s = %s, want JSON array", key, detail[key])
		}
	}
	var active, history []tracker.Blocker
	if err := json.Unmarshal(detail["active_blockers"], &active); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(detail["blocker_history"], &history); err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].Kind != "question" || len(history) != 1 || history[0].Kind != "dependency" {
		t.Fatalf("blocker split: active=%+v history=%+v", active, history)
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
