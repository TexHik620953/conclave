package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/tracker"
)

func TestWorkspaceSummaryBoardAndTranscriptBudgets(t *testing.T) {
	project := filepath.Join(testHome(t), "Summary Project")
	st, tr := testBoard(t, project)
	ctx := t.Context()
	now := time.Now()
	long := strings.Repeat("context-block ", 600)
	runTasks := make([]domain.Task, 0, 8)
	for i := 1; i <= 8; i++ {
		in := tracker.CreateInput{
			Title: fmt.Sprintf("Task %d", i), Description: long, Context: long, Complexity: 2, Priority: 3,
			Status: tracker.StatusReady, CreatedBy: "user", WriteScope: []string{fmt.Sprintf("pkg%d/file.go", i)},
			Acceptance: []string{long},
		}
		if i == 8 {
			in.DependsOn = []string{runTasks[0].ID}
		}
		task, err := tr.Create(ctx, in, "user")
		if err != nil {
			t.Fatal(err)
		}
		runTasks = append(runTasks, domain.Task{
			ID: task.ID, BoardID: task.ID, Title: task.Title, Spec: long, Acceptance: []string{long},
			Complexity: 2, Priority: 3, WorkerID: "coder", Kind: "work", Status: domain.TaskPending,
			VerifyOutput: long, Diff: long, Summary: long, Attempts: i,
		})
	}
	transcript := make([]domain.Message, 0, 40)
	for i := 0; i < 40; i++ {
		role := domain.RoleUser
		if i%2 == 1 {
			role = domain.RoleAssistant
		}
		transcript = append(transcript, domain.Message{
			ID: fmt.Sprintf("m%02d", i), Role: role, CreatedAt: now.Add(time.Duration(i) * time.Second),
			Content: fmt.Sprintf("TRANSCRIPT-SENTINEL-%02d %s", i, strings.Repeat("message-body ", 180)),
		})
	}
	sess := &domain.Session{
		ID: "ses_long", Title: "Long Team session", Cwd: project, Mode: domain.ModeConclave,
		Model: "fake/model", Effort: "medium", ConclaveMessages: transcript, CreatedAt: now, UpdatedAt: now,
	}
	if err := st.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}
	run := &domain.Run{
		ID: "run_long", SessionID: sess.ID, Phase: domain.RunPaused, Goal: "Summary fixture",
		OriginalGoal: "Summary fixture", Error: "fixture paused", MaxIterations: 4,
		Tasks: runTasks, CreatedAt: now, UpdatedAt: now,
		Plan: &domain.Plan{Goal: "Summary fixture", Acceptance: []string{long}, Tasks: runTasks},
	}
	if err := st.SaveRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	s := NewServer()
	defer closeTestServer(s)
	handler := s.Handler()
	ws, _ := openTestProject(t, s, project)
	wsID := ws.ID
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/state?id="+wsID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("state: %d %s", w.Code, w.Body)
	}
	stateBody := w.Body.Bytes()
	if len(stateBody) > 30*1024 {
		t.Fatalf("workspace summary is %d bytes, budget 30720", len(stateBody))
	}
	if bytes.Contains(stateBody, []byte("TRANSCRIPT-SENTINEL-")) {
		t.Fatal("workspace summary still contains transcript history")
	}
	var statePayload map[string]any
	if err := json.Unmarshal(stateBody, &statePayload); err != nil {
		t.Fatal(err)
	}
	state, _ := statePayload["state"].(map[string]any)
	session, _ := state["session"].(map[string]any)
	if session == nil || session["messages"] != nil || session["conclave_messages"] != nil {
		t.Fatalf("state session still carries transcript: %+v", session)
	}
	if session["message_count"] != float64(40) || session["last_message_id"] != "m39" {
		t.Fatalf("session transcript metadata = %+v", session)
	}
	conclaveDTO, _ := statePayload["conclave"].(map[string]any)
	if conclaveDTO == nil || conclaveDTO["messages"] != nil {
		t.Fatalf("conclave snapshot still carries messages: %+v", conclaveDTO)
	}
	runDTO, _ := conclaveDTO["run"].(map[string]any)
	runTaskDTO, _ := runDTO["tasks"].([]any)
	if len(runTaskDTO) != 8 {
		t.Fatalf("run tasks = %d", len(runTaskDTO))
	}
	if first, _ := runTaskDTO[0].(map[string]any); first["spec"] != nil || first["diff"] != nil || first["verify_output"] != nil {
		t.Fatalf("run summary still carries heavy task fields: %+v", first)
	}
	server, _ := statePayload["server"].(map[string]any)
	if generation, _ := server["generation"].(string); generation == "" {
		t.Fatalf("missing server generation: %+v", statePayload["server"])
	}
	if resources, _ := statePayload["resources"].(map[string]any); resources["board"] == nil || resources["transcript"] == nil {
		t.Fatalf("missing resource revisions: %+v", statePayload["resources"])
	}

	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/board?id="+wsID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("board: %d %s", w.Code, w.Body)
	}
	boardBody := w.Body.Bytes()
	if len(boardBody) > 25*1024 {
		t.Fatalf("board list is %d bytes, budget 25600", len(boardBody))
	}
	var board struct {
		Tasks    []map[string]any `json:"tasks"`
		Revision int64            `json:"revision"`
	}
	if err := json.Unmarshal(boardBody, &board); err != nil {
		t.Fatal(err)
	}
	if len(board.Tasks) != 8 {
		t.Fatalf("board tasks = %d", len(board.Tasks))
	}
	var blocked map[string]any
	for _, task := range board.Tasks {
		if task["context"] != nil || task["diff"] != nil || task["verify_output"] != nil {
			t.Fatalf("board summary carries heavy fields: %+v", task)
		}
		if task["title"] == "Task 8" {
			blocked = task
		}
	}
	if blocked == nil {
		t.Fatal("Task 8 missing from board summary")
	}
	blockers, _ := blocked["blockers"].([]any)
	if len(blockers) != 1 {
		t.Fatalf("active blockers = %+v", blocked["blockers"])
	}

	url := "/api/transcript?id=" + wsID + "&session_id=ses_long&mode=conclave&limit=10"
	for _, offset := range []int{30, 20} {
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, url, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("transcript: %d %s", w.Code, w.Body)
		}
		var page struct {
			Messages   []domain.Message `json:"messages"`
			Offset     int              `json:"offset"`
			Total      int              `json:"total"`
			HasOlder   bool             `json:"has_older"`
			NextBefore *int             `json:"next_before"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Messages) != 10 || page.Offset != offset || page.Total != 40 || !page.HasOlder || page.NextBefore == nil || *page.NextBefore != offset {
			t.Fatalf("page %d: offset %d total %d older %v next %v messages %d", offset, page.Offset, page.Total, page.HasOlder, page.NextBefore, len(page.Messages))
		}
		for i, msg := range page.Messages {
			if msg.Content != transcript[offset+i].Content {
				t.Fatalf("unexpected transcript message at %d: %.30q", offset+i, msg.Content)
			}
		}
		url += fmt.Sprintf("&before=%d", *page.NextBefore)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/transcript?id="+wsID+"&session_id=stale&limit=10", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale session transcript = %d %s", w.Code, w.Body)
	}
}
