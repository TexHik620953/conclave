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

func testHome(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	return root
}

func testStore(t *testing.T, project string) *store.Store {
	t.Helper()
	if _, err := config.EnsureSeed(project); err != nil {
		t.Fatal(err)
	}
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Tests close the database before reopening the project. Also close it
	// on setup failures so Windows can remove the temporary directory.
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func testBoard(t *testing.T, project string) (*store.Store, *tracker.Service) {
	t.Helper()
	st := testStore(t, project)
	tr, err := tracker.New(st.DB(), project)
	if err != nil {
		t.Fatal(err)
	}
	return st, tr
}

func moveTestTask(t *testing.T, tr *tracker.Service, id string, statuses ...tracker.TaskStatus) {
	t.Helper()
	for _, status := range statuses {
		if _, err := tr.Transition(t.Context(), id, status, "test"); err != nil {
			t.Fatalf("transition %s -> %s: %v", id, status, err)
		}
	}
}

func finishTestTask(t *testing.T, tr *tracker.Service, id string) {
	t.Helper()
	moveTestTask(t, tr, id, tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone)
}

func closeTestServer(s *Server) {
	for _, ws := range s.workspaces {
		_ = ws.App.Close()
	}
	s.global.Close()
}

func openTestProject(t *testing.T, s *Server, project string) (*workspace, []byte) {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"path": project})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspace/open", bytes.NewReader(body)))
	if w.Code != http.StatusOK {
		t.Fatalf("open workspace: %d %s", w.Code, w.Body)
	}
	var opened struct{ Workspace struct{ ID string } }
	if err := json.Unmarshal(w.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	ws := s.get(opened.Workspace.ID)
	if ws == nil {
		t.Fatal("opened workspace is missing")
	}
	return ws, w.Body.Bytes()
}

func openTestWorkspace(t *testing.T) (*Server, *workspace) {
	t.Helper()
	testHome(t)
	project := t.TempDir()
	s := NewServer()
	t.Cleanup(func() { closeTestServer(s) })
	ws, _ := openTestProject(t, s, project)
	return s, ws
}

// Exercise the delivery fixture across a database reopen: historical blockers,
// a rejected attempt, a long transcript, finish_run and an old checkpoint.
func TestSyntheticFixtureCoversDeliveryScenarios(t *testing.T) {
	project := filepath.Join(testHome(t), "Synthetic Fixture")
	initTestRepo(t, project)
	writeTestModels(t, "http://127.0.0.1:1")
	ctx := t.Context()
	st, tr := testBoard(t, project)
	now := time.Now()
	sess := &domain.Session{
		ID: "ses_fixture", Title: "Synthetic P0 fixture", Cwd: project, Mode: domain.ModeConclave,
		Model: "fake/model", Effort: "medium", CreatedAt: now, UpdatedAt: now,
		ConclaveMessages: []domain.Message{
			{ID: "u1", Role: domain.RoleUser, Content: strings.Repeat("long user message ", 4000), CreatedAt: now},
			{ID: "a1", Role: domain.RoleAssistant, ToolCalls: []domain.ToolCall{{ID: "finish", Name: "finish_run", Arguments: `{"summary":"done"}`}}, CreatedAt: now},
			{ID: "t1", Role: domain.RoleTool, ToolCallID: "finish", Name: "finish_run", Content: "Run marked complete.", CreatedAt: now},
		},
	}
	if err := st.SaveSession(ctx, sess); err != nil {
		t.Fatal(err)
	}

	createTask := func(title string, deps ...string) *tracker.Task {
		t.Helper()
		task, err := tr.Create(ctx, tracker.CreateInput{
			Title: title, DependsOn: deps, RunID: "run_fixture", BatchID: "run_fixture",
			Status: tracker.StatusReady, Complexity: 2, Priority: 3, CreatedBy: "user",
		}, "user")
		if err != nil {
			t.Fatal(err)
		}
		return task
	}

	// Resolved blocker: the child was blocked by its dependency, then unblocked
	// and completed when the dependency became Done.
	dep := createTask("Dependency task")
	child := createTask("Child with resolved blocker", dep.ID)
	finishTestTask(t, tr, dep.ID)
	child, err := tr.Get(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	resolved := false
	for _, blocker := range child.Blockers {
		if blocker.RefID == dep.ID && blocker.ResolvedAt != nil {
			resolved = true
		}
	}
	if !resolved {
		t.Fatalf("fixture lost resolved dependency blocker: %+v", child.Blockers)
	}
	finishTestTask(t, tr, child.ID)

	// Rejected result with a retry: the first attempt is rejected into Ready,
	// the second attempt completes.
	retry := createTask("Rejected then retried")
	claimed, err := tr.ClaimNextIn(ctx, tracker.ProjectScope, "coder", nil, time.Minute)
	if err != nil || claimed == nil || claimed.ID != retry.ID {
		t.Fatalf("claim retry task: %#v %v", claimed, err)
	}
	moveTestTask(t, tr, retry.ID, tracker.StatusInProgress)
	if _, err := tr.SaveResult(ctx, retry.ID, "att_1", 1, "first attempt"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.TransitionAt(ctx, retry.ID, 0, tracker.StatusReview, "coder", ""); err != nil {
		t.Fatal(err)
	}
	moveTestTask(t, tr, retry.ID, tracker.StatusReady)
	results, err := tr.Results(ctx, retry.ID)
	if err != nil || len(results) == 0 || results[0].Verdict != "rejected" {
		t.Fatalf("rejected retry result = %+v %v", results, err)
	}
	claimed, err = tr.ClaimNextIn(ctx, tracker.ProjectScope, "coder", nil, time.Minute)
	if err != nil || claimed == nil || claimed.ID != retry.ID {
		t.Fatalf("second claim: %#v %v", claimed, err)
	}
	moveTestTask(t, tr, retry.ID, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone)

	for i := 4; i <= 7; i++ {
		task := createTask(fmt.Sprintf("Completed task %d", i))
		finishTestTask(t, tr, task.ID)
	}
	cancelled := createTask("Cancelled task")
	if _, err := tr.TransitionAt(ctx, cancelled.ID, 0, tracker.StatusCancelled, "user", "superseded"); err != nil {
		t.Fatal(err)
	}

	run := &domain.Run{
		ID: "run_fixture", SessionID: sess.ID, Phase: domain.RunCompleted, Goal: "Synthetic fixture",
		OriginalGoal: "Synthetic fixture", MaxIterations: 3, CreatedAt: now, UpdatedAt: now,
		Tasks: []domain.Task{{ID: "first", BoardID: dep.ID, Title: dep.Title, Status: domain.TaskDone}},
	}
	if err := st.SaveRun(ctx, run); err != nil {
		t.Fatal(err)
	}
	oldCheckpoint := filepath.Join(project, ".conclave", "board", "project", "old.resume.json")
	if err := os.MkdirAll(filepath.Dir(oldCheckpoint), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(oldCheckpoint, []byte(`{"task_id":"old","messages":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	s := NewServer()
	defer closeTestServer(s)
	ws, summary := openTestProject(t, s, project)
	var opened struct {
		State struct {
			Session struct {
				MessageCount int `json:"message_count"`
			} `json:"session"`
		} `json:"state"`
	}
	if err := json.Unmarshal(summary, &opened); err != nil {
		t.Fatal(err)
	}
	if len(summary) > 30*1024 {
		t.Fatalf("fixture summary is %d bytes", len(summary))
	}
	if opened.State.Session.MessageCount != 3 {
		t.Fatalf("fixture session message_count = %d", opened.State.Session.MessageCount)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/board?id="+ws.ID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("board fixture: %d %s", w.Code, w.Body)
	}
	var board struct {
		Tasks []boardTaskSummary `json:"tasks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	var doneCount, cancelledCount int
	for _, task := range board.Tasks {
		switch task.Status {
		case tracker.StatusDone:
			doneCount++
		case tracker.StatusCancelled:
			cancelledCount++
		}
		if len(task.Blockers) != 0 {
			t.Fatalf("terminal task %s exposes blockers: %+v", task.ID, task.Blockers)
		}
	}
	if doneCount != 7 || cancelledCount != 1 || len(board.Tasks) != 8 {
		t.Fatalf("fixture counts: done=%d cancelled=%d total=%d", doneCount, cancelledCount, len(board.Tasks))
	}
	if _, err := os.Stat(oldCheckpoint); err != nil {
		t.Fatal(err)
	}
}
