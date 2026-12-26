package board

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/tracker"
)

func checkpointTestRepo(t *testing.T) (string, string) {
	t.Helper()
	root := t.TempDir()
	cmd := exec.Command("git", "init", "-q")
	cmd.Dir = root
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	for _, args := range [][]string{
		{"config", "user.email", "checkpoint@example.com"},
		{"config", "user.name", "checkpoint"},
		{"config", "core.autocrlf", "false"},
	} {
		cmd = exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "."}, {"commit", "-qm", "init"}} {
		cmd = exec.Command("git", args...)
		cmd.Dir = root
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	return root, filepath.Join(root, ".conclave", "board", filepath.Base(root))
}

func TestTaskCheckpointRoundTrip(t *testing.T) {
	dir, boardDir := checkpointTestRepo(t)
	worktree := filepath.Join(boardDir, "TASK-1-a1")
	repo := gitx.Repo{Dir: dir}
	head, _ := repo.Head(context.Background())
	if err := repo.WorktreeAdd(context.Background(), worktree, "task-checkpoint", head); err != nil {
		t.Fatal(err)
	}
	cp := &taskCheckpoint{TaskID: "TASK-1", RepoDir: dir, Branch: "task-checkpoint", Dir: worktree, Base: head, Messages: []domain.Message{{ID: "m1", Role: domain.RoleUser, Content: "work"}}}
	saveTaskCheckpoint(boardDir, cp)
	got, ok := loadTaskCheckpoint(context.Background(), dir, boardDir, "TASK-1")
	if !ok || got.Branch != "task-checkpoint" || len(got.Messages) != 1 {
		t.Fatalf("checkpoint not restored: %#v ok=%v", got, ok)
	}
	removeTaskCheckpoint(boardDir, "TASK-1")
	if _, ok := loadTaskCheckpoint(context.Background(), dir, boardDir, "TASK-1"); ok {
		t.Fatal("checkpoint still exists")
	}
}

func TestTaskCheckpointRejectsNewerFormat(t *testing.T) {
	dir, boardDir := checkpointTestRepo(t)
	worktree := filepath.Join(boardDir, "TASK-2-a1")
	repo := gitx.Repo{Dir: dir}
	head, _ := repo.Head(context.Background())
	if err := repo.WorktreeAdd(context.Background(), worktree, "task-checkpoint-v2", head); err != nil {
		t.Fatal(err)
	}
	future := &taskCheckpoint{
		Version: checkpointFormatVersion + 1, TaskID: "TASK-2", RepoDir: dir, Branch: "task-checkpoint-v2", Dir: worktree, Base: head,
		Messages: []domain.Message{{ID: "m1", Role: domain.RoleUser, Content: "future"}},
	}
	raw, err := json.Marshal(future)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(boardDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(boardDir, "TASK-2.resume.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := loadTaskCheckpoint(context.Background(), dir, boardDir, "TASK-2"); ok {
		t.Fatalf("future checkpoint format was accepted: %#v", got)
	}
	// Checkpoints without a version field remain readable for migration.
	legacy := &taskCheckpoint{TaskID: "TASK-2", RepoDir: dir, Branch: "task-checkpoint-v2", Dir: worktree, Base: head}
	legacy.Version = 0
	raw, _ = json.Marshal(legacy)
	if err := os.WriteFile(filepath.Join(boardDir, "TASK-2.resume.json"), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := loadTaskCheckpoint(context.Background(), dir, boardDir, "TASK-2"); !ok || got.TaskID != "TASK-2" {
		t.Fatalf("legacy checkpoint without version rejected: %#v ok=%v", got, ok)
	}
}

func TestTaskCheckpointRejectsPathsOutsideWorkspace(t *testing.T) {
	oldRoot, oldBoard := checkpointTestRepo(t)
	oldWorktree := filepath.Join(oldBoard, "TASK-1-a1")
	repo := gitx.Repo{Dir: oldRoot}
	head, _ := repo.Head(context.Background())
	if err := repo.WorktreeAdd(context.Background(), oldWorktree, "old-task", head); err != nil {
		t.Fatal(err)
	}
	oldCP := &taskCheckpoint{TaskID: "TASK-1", RepoDir: oldRoot, Branch: "old-task", Dir: oldWorktree, Base: head}
	oldBytes, err := json.Marshal(oldCP)
	if err != nil {
		t.Fatal(err)
	}

	newRoot, newBoard := checkpointTestRepo(t)
	// The moved workspace copied the old checkpoint verbatim.
	if err := os.MkdirAll(newBoard, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(newBoard, "TASK-1.resume.json"), oldBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if got, ok := loadTaskCheckpoint(context.Background(), newRoot, newBoard, "TASK-1"); ok {
		t.Fatalf("stale checkpoint from old path accepted: %#v", got)
	}

	// Even a worktree directory copied inside the new workspace keeps a .git
	// pointer to the old repository, so it must not be resumed either.
	copiedDir := filepath.Join(newBoard, "TASK-2-a1")
	if err := os.MkdirAll(copiedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	oldPointer := "gitdir: " + filepath.ToSlash(filepath.Join(oldRoot, ".git", "worktrees", "TASK-2-a1"))
	if err := os.WriteFile(filepath.Join(copiedDir, ".git"), []byte(oldPointer+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	copiedCP := &taskCheckpoint{TaskID: "TASK-2", RepoDir: newRoot, Branch: "old-task-2", Dir: copiedDir, Base: head}
	saveTaskCheckpoint(newBoard, copiedCP)
	if got, ok := loadTaskCheckpoint(context.Background(), newRoot, newBoard, "TASK-2"); ok {
		t.Fatalf("foreign worktree accepted: %#v", got)
	}
	if dir, branch, ok := findExistingWorktree(context.Background(), newRoot, newBoard, "TASK-2", newRoot); ok {
		t.Fatalf("foreign existing worktree accepted: %s %s", dir, branch)
	}
}

func TestRunnerIgnoresStaleCheckpointFromOldWorkspace(t *testing.T) {
	oldRoot, oldBoard := checkpointTestRepo(t)
	oldWorktree := filepath.Join(oldBoard, "TASK-1-a1")
	oldRepo := gitx.Repo{Dir: oldRoot}
	oldHead, _ := oldRepo.Head(context.Background())
	if err := oldRepo.WorktreeAdd(context.Background(), oldWorktree, "old-runner-branch", oldHead); err != nil {
		t.Fatal(err)
	}

	dir, tr := setupRunnerRepo(t)
	task := createFeatureTask(t, tr, tracker.CreateInput{Title: "write after move", Description: "write done.txt", WriteScope: []string{"done.txt"}})
	newBoard := filepath.Join(dir, ".conclave", "board", filepath.Base(dir))
	if err := os.MkdirAll(newBoard, 0o755); err != nil {
		t.Fatal(err)
	}
	stale := &taskCheckpoint{
		TaskID: task.ID, RepoDir: oldRoot, Branch: "old-runner-branch", Dir: oldWorktree, Base: oldHead,
		Messages: []domain.Message{{ID: "old", Role: domain.RoleUser, Content: "this old checkpoint must not run"}},
	}
	saveTaskCheckpoint(newBoard, stale)

	profile := config.Profile{
		Workers: []config.WorkerConfig{{ID: "coder", Model: "fake/m", Complexity: []int{1}, Instances: 1}},
		Limits:  config.Limits{MaxParallel: 1},
	}
	setupFeatureRunner(t, dir, tr, &config.Config{}, profile, fakeFactory(&fakeClient{}))
	got := waitTaskStatus(t, tr, task.ID, tracker.StatusReview, tracker.StatusBlocked, tracker.StatusBacklog)
	if got.Status != tracker.StatusReview {
		t.Fatalf("task status = %s failure=%s", got.Status, got.FailureReason)
	}
	if _, err := os.Stat(filepath.Join(oldWorktree, "done.txt")); !os.IsNotExist(err) {
		t.Fatalf("stale checkpoint worktree was used (done.txt exists): %v", err)
	}
	freshWorktree := filepath.Join(newBoard, task.ID+"-a1")
	if _, err := os.Stat(filepath.Join(freshWorktree, "done.txt")); err != nil {
		t.Fatalf("task did not run in a fresh workspace worktree: %v", err)
	}
	if head, _ := oldRepo.Head(context.Background()); head != oldHead {
		t.Fatalf("old workspace HEAD changed: %s -> %s", oldHead, head)
	}
	comments, _ := tr.Comments(context.Background(), task.ID)
	found := false
	for _, c := range comments {
		if strings.Contains(c.Body, "ignored checkpoint") {
			found = true
		}
	}
	if !found {
		t.Fatalf("missing stale checkpoint notice: %+v", comments)
	}
}

func TestRepairCheckpointDanglingToolCall(t *testing.T) {
	msgs := []domain.Message{{
		ID: "a1", Role: domain.RoleAssistant, CreatedAt: time.Now(),
		ToolCalls: []domain.ToolCall{{ID: "call1", Name: "shell"}},
	}}
	repaired := repairCheckpointMessages(msgs)
	if len(repaired) != 2 || repaired[1].Role != domain.RoleTool || repaired[1].ToolCallID != "call1" {
		t.Fatalf("unexpected repaired messages: %#v", repaired)
	}
}
