package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/store"
	"github.com/texhik/conclave/internal/tracker"
)

// TestSyntheticFixtureCoversDeliveryScenarios builds the P0 synthetic fixture
// from the delivery plan in a temporary directory only: temporary Git, SQLite,
// stub model config, 7 done tasks and 1 cancelled, resolved blockers, a rejected
// attempt with a retry, a long message, a finish_run tool result and an old
// checkpoint. It contains no user data or secrets.
func TestSyntheticFixtureCoversDeliveryScenarios(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	project := filepath.Join(root, "Synthetic Fixture")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	gitRun := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", project}, args...)...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	gitRun("init", "-q")
	gitRun("config", "user.email", "fixture@example.com")
	gitRun("config", "user.name", "fixture")
	gitRun("config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(project, "README.md"), []byte("fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	gitRun("add", ".")
	gitRun("commit", "-qm", "init")
	if _, err := config.EnsureSeed(project); err != nil {
		t.Fatal(err)
	}

	ctx := t.Context()
	st, err := store.Open(filepath.Join(project, ".conclave", "conclave.db"))
	if err != nil {
		t.Fatal(err)
	}
	tr, err := tracker.New(st.DB(), project)
	if err != nil {
		t.Fatal(err)
	}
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

	createTask := func(in tracker.CreateInput) tracker.Task {
		t.Helper()
		if in.Status == "" {
			in.Status = tracker.StatusReady
		}
		if in.Complexity == 0 {
			in.Complexity = 2
		}
		if in.Priority == 0 {
			in.Priority = 3
		}
		if in.CreatedBy == "" {
			in.CreatedBy = "user"
		}
		task, err := tr.Create(ctx, in, "user")
		if err != nil {
			t.Fatal(err)
		}
		return *task
	}
	moveTo := func(id string, statuses ...tracker.TaskStatus) tracker.Task {
		t.Helper()
		var task *tracker.Task
		for _, status := range statuses {
			updated, err := tr.Transition(ctx, id, status, "fixture")
			if err != nil {
				t.Fatalf("transition %s -> %s: %v", id, status, err)
			}
			task = updated
		}
		if task == nil {
			task, _ = tr.Get(ctx, id)
		}
		return *task
	}

	// Resolved blocker: the child was blocked by its dependency, then unblocked
	// and completed when the dependency became Done.
	dep := createTask(tracker.CreateInput{Title: "Dependency task", RunID: "run_fixture", BatchID: "run_fixture"})
	child := createTask(tracker.CreateInput{Title: "Child with resolved blocker", DependsOn: []string{dep.ID}, RunID: "run_fixture", BatchID: "run_fixture"})
	moveTo(dep.ID, tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone)
	childRef, err := tr.Get(ctx, child.ID)
	if err != nil {
		t.Fatal(err)
	}
	child = *childRef
	resolved := false
	for _, blocker := range child.Blockers {
		if blocker.RefID == dep.ID && blocker.ResolvedAt != nil {
			resolved = true
		}
	}
	if !resolved {
		t.Fatalf("fixture lost resolved dependency blocker: %+v", child.Blockers)
	}
	moveTo(child.ID, tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone)

	// Rejected result with a retry: the first attempt is rejected into Ready,
	// the second attempt completes.
	retry := createTask(tracker.CreateInput{Title: "Rejected then retried", RunID: "run_fixture", BatchID: "run_fixture"})
	claimed, err := tr.ClaimNextIn(ctx, tracker.ProjectScope, "coder", nil, time.Minute)
	if err != nil || claimed == nil || claimed.ID != retry.ID {
		t.Fatalf("claim retry task: %#v %v", claimed, err)
	}
	moveTo(retry.ID, tracker.StatusInProgress)
	if _, err := tr.SaveResult(ctx, retry.ID, "att_1", 1, "first attempt"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.TransitionAt(ctx, retry.ID, 0, tracker.StatusReview, "coder", ""); err != nil {
		t.Fatal(err)
	}
	reviewed := moveTo(retry.ID, tracker.StatusReady)
	results, err := tr.Results(ctx, reviewed.ID)
	if err != nil || len(results) == 0 || results[0].Verdict != "rejected" {
		t.Fatalf("rejected retry result = %+v %v", results, err)
	}
	claimed, err = tr.ClaimNextIn(ctx, tracker.ProjectScope, "coder", nil, time.Minute)
	if err != nil || claimed == nil || claimed.ID != retry.ID {
		t.Fatalf("second claim: %#v %v", claimed, err)
	}
	moveTo(retry.ID, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone)

	done := 3 // dependency, child, retried task
	for done < 7 {
		task := createTask(tracker.CreateInput{Title: fmt.Sprintf("Completed task %d", done+1), RunID: "run_fixture", BatchID: "run_fixture"})
		moveTo(task.ID, tracker.StatusClaimed, tracker.StatusInProgress, tracker.StatusReview, tracker.StatusDone)
		done++
	}
	cancelled := createTask(tracker.CreateInput{Title: "Cancelled task", RunID: "run_fixture", BatchID: "run_fixture"})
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
		t.Fatalf("open fixture: %d %s", w.Code, w.Body)
	}
	var opened struct {
		Workspace struct {
			ID string `json:"id"`
		} `json:"workspace"`
		State struct {
			Session struct {
				MessageCount int `json:"message_count"`
			} `json:"session"`
		} `json:"state"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &opened); err != nil {
		t.Fatal(err)
	}
	if len(w.Body.Bytes()) > 30*1024 {
		t.Fatalf("fixture summary is %d bytes", len(w.Body.Bytes()))
	}
	if opened.State.Session.MessageCount != 3 {
		t.Fatalf("fixture session message_count = %d", opened.State.Session.MessageCount)
	}
	w = httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/board?id="+opened.Workspace.ID, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("board fixture: %d %s", w.Code, w.Body)
	}
	var board struct {
		Tasks []boardTaskSummary `json:"tasks"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &board); err != nil {
		t.Fatal(err)
	}
	var doneCount, cancelledCount, resolvedBlockers int
	for _, task := range board.Tasks {
		switch task.Status {
		case tracker.StatusDone:
			doneCount++
		case tracker.StatusCancelled:
			cancelledCount++
		}
		for _, blocker := range task.Blockers {
			returned, err := tr.Get(ctx, task.ID)
			if err == nil {
				for _, full := range returned.Blockers {
					if full.Kind == blocker.Kind && full.RefID == blocker.RefID && full.ResolvedAt != nil {
						resolvedBlockers++
					}
				}
			}
		}
	}
	if doneCount != 7 || cancelledCount != 1 || resolvedBlockers != 0 {
		t.Fatalf("fixture counts: done=%d cancelled=%d active-blockers=%d", doneCount, cancelledCount, resolvedBlockers)
	}
	if _, err := os.Stat(oldCheckpoint); err != nil {
		t.Fatal(err)
	}
}
