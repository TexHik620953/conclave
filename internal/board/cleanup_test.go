package board

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/texhik/conclave/internal/gitx"
)

func cleanupGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v %s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func cleanupTestRoot(t *testing.T) string {
	t.Helper()
	// Git expands Windows 8.3 aliases when listing registered worktrees.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestPlanAndApplyWorktreeCleanupOnlyRemovesSafeMergedWorktrees(t *testing.T) {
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
	head, err := repo.Head(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	boardDir := filepath.Join(root, ".conclave", "board", filepath.Base(root))
	ctx := context.Background()

	makeWorktree := func(task, branch string, dirty bool) string {
		dir := filepath.Join(boardDir, task)
		if err := repo.WorktreeAdd(ctx, dir, branch, head); err != nil {
			t.Fatal(err)
		}
		if dirty {
			if err := os.WriteFile(filepath.Join(dir, "dirty.txt"), []byte("keep me\n"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	safe := makeWorktree("T-1-a1", "conclave/board/T-1-a1", false)
	// A dirty worktree whose branch is otherwise integrated must still be skipped.
	dirty := makeWorktree("T-2-a1", "conclave/board/T-2-a1", true)
	// An open checkpoint blocks cleanup even for a clean merged worktree.
	checkpointed := makeWorktree("T-3-a1", "conclave/board/T-3-a1", false)
	if err := os.WriteFile(filepath.Join(boardDir, "T-3.resume.json"), []byte(`{"task_id":"T-3","dir":`+quoteJSON(checkpointed)+`}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A branch with an unmerged commit is not integrated and must stay.
	unmerged := makeWorktree("T-4-a1", "conclave/board/T-4-a1", false)
	if err := os.WriteFile(filepath.Join(unmerged, "feature.txt"), []byte("feature\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cleanupGit(t, unmerged, "add", ".")
	cleanupGit(t, unmerged, "commit", "-qm", "unmerged feature")

	plan, err := PlanWorktreeCleanup(ctx, root, root)
	if err != nil {
		t.Fatal(err)
	}
	if len(plan) != 4 {
		t.Fatalf("plan candidates = %d: %+v", len(plan), plan)
	}
	byPath := map[string]CleanupCandidate{}
	for _, candidate := range plan {
		byPath[filepath.Clean(candidate.Path)] = candidate
	}
	if !byPath[filepath.Clean(safe)].Safe {
		t.Fatalf("clean merged worktree not safe: %+v", byPath[filepath.Clean(safe)])
	}
	if byPath[filepath.Clean(dirty)].Safe || !strings.Contains(byPath[filepath.Clean(dirty)].Reason, "uncommitted") {
		t.Fatalf("dirty worktree status: %+v", byPath[filepath.Clean(dirty)])
	}
	if byPath[filepath.Clean(checkpointed)].Safe || !strings.Contains(byPath[filepath.Clean(checkpointed)].Reason, "checkpoint") {
		t.Fatalf("checkpoint worktree status: %+v", byPath[filepath.Clean(checkpointed)])
	}
	if byPath[filepath.Clean(unmerged)].Safe || !strings.Contains(byPath[filepath.Clean(unmerged)].Reason, "not integrated") {
		t.Fatalf("unmerged worktree status: %+v", byPath[filepath.Clean(unmerged)])
	}
	removed, err := ApplyWorktreeCleanup(ctx, root, plan)
	if err != nil {
		t.Fatal(err)
	}
	if len(removed) != 1 || filepath.Clean(removed[0]) != filepath.Clean(safe) {
		t.Fatalf("removed = %v", removed)
	}
	if _, err := os.Stat(safe); !os.IsNotExist(err) {
		t.Fatalf("safe worktree still exists: %v", err)
	}
	if repo.BranchExists(ctx, "conclave/board/T-1-a1") {
		t.Fatal("merged safe branch was not removed")
	}
	for _, kept := range []string{dirty, checkpointed, unmerged} {
		if _, err := os.Stat(kept); err != nil {
			t.Fatalf("unsafe worktree %s was removed: %v", kept, err)
		}
	}
}

func quoteJSON(s string) string {
	return `"` + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), `"`, `\"`) + `"`
}
