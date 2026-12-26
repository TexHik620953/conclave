package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

func TestWorkspaceSummaryBoardAndTranscriptBudgets(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	project := filepath.Join(root, "Summary Project")
	if _, err := config.EnsureSeed(project); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := tracker.New(st.DB(), project)
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	now := time.Now()
	long := strings.Repeat("context-block ", 600)
	dep, err := tr.Create(ctx, tracker.CreateInput{
		Title: "Dependency", Description: long, Context: long, Complexity: 2, Priority: 3,
		Status: tracker.StatusReady, CreatedBy: "user", WriteScope: []string{"dep/file.go"},
		Acceptance: []string{long},
	}, "user")
	if err != nil {
		t.Fatal(err)
	}
	trackerTasks := []tracker.Task{*dep}
	for i := 2; i <= 8; i++ {
		in := tracker.CreateInput{
			Title: fmt.Sprintf("Task %d", i), Description: long, Context: long, Complexity: 2, Priority: 3,
			Status: tracker.StatusReady, CreatedBy: "user", WriteScope: []string{fmt.Sprintf("pkg%d/file.go", i)},
			Acceptance: []string{long},
		}
		if i == 8 {
			in.DependsOn = []string{dep.ID}
		}
		task, err := tr.Create(ctx, in, "user")
		if err != nil {
			t.Fatal(err)
		}
		trackerTasks = append(trackerTasks, *task)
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
	runTasks := make([]domain.Task, 0, len(trackerTasks))
	for i, task := range trackerTasks {
		runTasks = append(runTasks, domain.Task{
			ID: task.ID, BoardID: task.ID, Title: task.Title, Spec: long, Acceptance: []string{long},
			Complexity: 2, Priority: 3, WorkerID: "coder", Kind: "work", Status: domain.TaskPending,
			VerifyOutput: long, Diff: long, Summary: long, Attempts: i + 1,
		})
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
	defer func() {
		for _, ws := range s.workspaces {
			_ = ws.App.Close()
		}
		s.global.Close()
	}()
	handler := s.Handler()
	openBody, _ := json.Marshal(map[string]any{"path": project})
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspace/open", bytes.NewReader(openBody)))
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
	wsID := opened.Workspace.ID

	w = httptest.NewRecorder()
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
	if int(session["message_count"].(float64)) != 40 || session["last_message_id"] != "m39" {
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
	if server, _ := statePayload["server"].(map[string]any); server["generation"] == "" {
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

	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/transcript?id="+wsID+"&session_id=ses_long&mode=conclave&limit=10", nil))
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
	if len(page.Messages) != 10 || page.Offset != 30 || page.Total != 40 || !page.HasOlder || page.NextBefore == nil || *page.NextBefore != 30 {
		t.Fatalf("latest page = offset %d total %d older %v next %v messages %d", page.Offset, page.Total, page.HasOlder, page.NextBefore, len(page.Messages))
	}
	if !strings.HasPrefix(page.Messages[0].Content, "TRANSCRIPT-SENTINEL-30") || !strings.HasPrefix(page.Messages[9].Content, "TRANSCRIPT-SENTINEL-39") {
		t.Fatalf("latest page messages = %q .. %q", page.Messages[0].Content[:30], page.Messages[9].Content[:30])
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, fmt.Sprintf("/api/transcript?id=%s&session_id=ses_long&mode=conclave&before=%d&limit=10", wsID, *page.NextBefore), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("older transcript: %d %s", w.Code, w.Body)
	}
	page = struct {
		Messages   []domain.Message `json:"messages"`
		Offset     int              `json:"offset"`
		Total      int              `json:"total"`
		HasOlder   bool             `json:"has_older"`
		NextBefore *int             `json:"next_before"`
	}{}
	if err := json.Unmarshal(w.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 10 || page.Offset != 20 || page.NextBefore == nil || *page.NextBefore != 20 || !strings.HasPrefix(page.Messages[0].Content, "TRANSCRIPT-SENTINEL-20") {
		t.Fatalf("older page = offset %d next %v first %q", page.Offset, page.NextBefore, page.Messages[0].Content[:30])
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/transcript?id="+wsID+"&session_id=stale&limit=10", nil))
	if w.Code != http.StatusConflict {
		t.Fatalf("stale session transcript = %d %s", w.Code, w.Body)
	}
	if _, err := os.Stat(project); err != nil {
		t.Fatal(err)
	}
}
