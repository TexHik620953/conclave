package board

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/gitx"
)

func TestCleanupTeamRunWorktreesHonoursProtectionAndIntegration(t *testing.T) {
	root := cleanupTestRoot(t)
	cleanupGit(t, root, "init", "-q")
	cleanupGit(t, root, "config", "user.email", "cleanup@example.com")
	cleanupGit(t, root, "config", "user.name", "cleanup")
	cleanupGit(t, root, "config", "core.autocrlf", "false")
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanupGit(t, root, "add", ".")
	cleanupGit(t, root, "commit", "-qm", "init")
	repo := gitx.Repo{Dir: root}
	ctx := context.Background()
	head, _ := repo.Head(ctx)
	cleanupGit(t, root, "branch", "conclave/run-safe/integration", head)
	cleanupGit(t, root, "branch", "conclave/run-active/integration", head)

	safeDir := filepath.Join(root, ".conclave", "runs", "safe", "tasks", "T-1-a1")
	activeDir := filepath.Join(root, ".conclave", "runs", "active", "tasks", "T-2-a1")
	if err := repo.WorktreeAdd(ctx, safeDir, "conclave/run-safe/tasks/T-1-a1", head); err != nil {
		t.Fatal(err)
	}
	if err := repo.WorktreeAdd(ctx, activeDir, "conclave/run-active/tasks/T-2-a1", head); err != nil {
		t.Fatal(err)
	}
	plan, err := PlanWorktreeCleanup(ctx, root, root, "active")
	if err != nil {
		t.Fatal(err)
	}
	byPath := map[string]CleanupCandidate{}
	for _, candidate := range plan {
		byPath[filepath.Clean(candidate.Path)] = candidate
	}
	if !byPath[filepath.Clean(safeDir)].Safe || byPath[filepath.Clean(safeDir)].Target != "conclave/run-safe/integration" {
		t.Fatalf("safe Team worktree = %+v", byPath[filepath.Clean(safeDir)])
	}
	if byPath[filepath.Clean(activeDir)].Safe || !strings.Contains(byPath[filepath.Clean(activeDir)].Reason, "active or resumable") {
		t.Fatalf("active Team worktree = %+v", byPath[filepath.Clean(activeDir)])
	}
	removed, err := ApplyWorktreeCleanup(ctx, root, plan, "active")
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || filepath.Clean(removed[0]) != filepath.Clean(safeDir) {
		t.Fatalf("removed = %v", removed)
	}
	if _, err := os.Stat(safeDir); !os.IsNotExist(err) {
		t.Fatalf("safe Team worktree still exists: %v", err)
	}
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("active Team worktree was removed: %v", err)
	}
	if repo.BranchExists(ctx, "conclave/run-safe/tasks/T-1-a1") {
		t.Fatal("integrated Team branch was not removed")
	}
	if !repo.BranchExists(ctx, "conclave/run-active/tasks/T-2-a1") {
		t.Fatal("active Team branch was removed")
	}
}
