package board

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/texhik/conclave/internal/gitx"
	"github.com/texhik/conclave/internal/pathx"
)

// CleanupCandidate describes one Conclave Board worktree considered by the
// explicit cleanup command. Safe candidates have a clean worktree, no open
// checkpoint and a branch already contained in the repository's target HEAD.
type CleanupCandidate struct {
	Repository string `json:"repository"`
	Path       string `json:"path"`
	Branch     string `json:"branch,omitempty"`
	Target     string `json:"target,omitempty"`
	Safe       bool   `json:"safe"`
	Reason     string `json:"reason"`
}

func protectedRunSet(ids []string) map[string]bool {
	out := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		out[id] = true
	}
	return out
}

func runWorktreeInfo(runsRoot, worktree string) (string, bool) {
	if !pathx.Within(runsRoot, worktree) {
		return "", false
	}
	rel, err := filepath.Rel(runsRoot, worktree)
	if err != nil {
		return "", false
	}
	parts := strings.Split(filepath.ToSlash(rel), "/")
	if len(parts) < 3 || parts[1] != "tasks" {
		return "", false
	}
	return parts[0], true
}

func boardCheckpointUsesDir(boardDir, worktree string) bool {
	entries, err := os.ReadDir(boardDir)
	if err != nil {
		return false
	}
	want := filepath.Clean(worktree)
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".resume.json") {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(boardDir, entry.Name()))
		if err != nil {
			continue
		}
		var cp struct {
			Dir string `json:"dir"`
		}
		if json.Unmarshal(raw, &cp) == nil && cp.Dir != "" && filepath.Clean(cp.Dir) == want {
			return true
		}
	}
	return false
}

// PlanWorktreeCleanup lists Board worktrees managed under workspaceRoot. It
// never deletes anything; ApplyWorktreeCleanup requires safe candidates.
func PlanWorktreeCleanup(ctx context.Context, repoDir, workspaceRoot string, protectedRuns ...string) ([]CleanupCandidate, error) {
	repo := gitx.Repo{Dir: repoDir}
	worktrees, err := repo.Worktrees(ctx)
	if err != nil {
		return nil, err
	}
	boardRoot := filepath.Join(workspaceRoot, ".conclave", "board")
	runsRoot := filepath.Join(workspaceRoot, ".conclave", "runs")
	protected := protectedRunSet(protectedRuns)
	var out []CleanupCandidate
	for _, wt := range worktrees {
		if wt.Bare || wt.Path == "" || filepath.Clean(wt.Path) == filepath.Clean(repoDir) {
			continue
		}
		runShort, isRunTask := runWorktreeInfo(runsRoot, wt.Path)
		if !pathx.Within(boardRoot, wt.Path) && !isRunTask {
			continue
		}
		c := CleanupCandidate{Repository: repoDir, Path: wt.Path, Branch: wt.Branch}
		if isRunTask {
			c.Target = "conclave/run-" + runShort + "/integration"
			switch {
			case protected[runShort]:
				c.Reason = "active or resumable Team run"
			case strings.TrimSpace(wt.Branch) == "":
				c.Reason = "detached worktree"
			case !repo.BranchExists(ctx, c.Target):
				c.Reason = "Team integration branch missing"
			case !repo.ContainsIn(ctx, "refs/heads/"+wt.Branch, "refs/heads/"+c.Target):
				c.Reason = "branch is not integrated into Team integration"
			default:
				dirty, err := (gitx.Repo{Dir: wt.Path}).Dirty(ctx)
				if err != nil {
					c.Reason = "cannot inspect worktree: " + err.Error()
				} else if dirty {
					c.Reason = "uncommitted changes or untracked files"
				} else {
					c.Safe = true
					c.Reason = "clean Team worktree, branch merged into integration"
				}
			}
			out = append(out, c)
			continue
		}
		c.Target = "HEAD"
		switch {
		case strings.TrimSpace(wt.Branch) == "":
			c.Reason = "detached worktree"
		case boardCheckpointUsesDir(filepath.Dir(wt.Path), wt.Path):
			c.Reason = "open task checkpoint"
		case !repo.ContainsIn(ctx, "refs/heads/"+wt.Branch, c.Target):
			c.Reason = "branch is not integrated into target HEAD"
		default:
			dirty, err := (gitx.Repo{Dir: wt.Path}).Dirty(ctx)
			if err != nil {
				c.Reason = "cannot inspect worktree: " + err.Error()
			} else if dirty {
				c.Reason = "uncommitted changes or untracked files"
			} else {
				c.Safe = true
				c.Reason = "clean worktree, no open checkpoint, branch merged into target HEAD"
			}
		}
		out = append(out, c)
	}
	return out, nil
}

// ApplyWorktreeCleanup removes only candidates that are still safe after a
// fresh scan. It never forces removal of dirty worktrees or open checkpoints.
func ApplyWorktreeCleanup(ctx context.Context, workspaceRoot string, candidates []CleanupCandidate, protectedRuns ...string) ([]string, error) {
	var removed []string
	repos := map[string]bool{}
	for _, candidate := range candidates {
		if !candidate.Safe {
			continue
		}
		fresh, err := PlanWorktreeCleanup(ctx, candidate.Repository, workspaceRoot, protectedRuns...)
		if err != nil {
			return removed, err
		}
		var current *CleanupCandidate
		for i := range fresh {
			if filepath.Clean(fresh[i].Path) == filepath.Clean(candidate.Path) {
				current = &fresh[i]
				break
			}
		}
		if current == nil || !current.Safe {
			reason := "no longer listed"
			if current != nil {
				reason = current.Reason
			}
			return removed, fmt.Errorf("refusing to remove %s: %s", candidate.Path, reason)
		}
		repo := gitx.Repo{Dir: current.Repository}
		if err := repo.WorktreeRemove(ctx, current.Path, false); err != nil {
			return removed, fmt.Errorf("remove worktree %s: %w", current.Path, err)
		}
		_ = repo.PruneWorktrees(ctx)
		target := current.Target
		if target == "" {
			target = "HEAD"
		}
		if current.Branch != "" && repo.BranchExists(ctx, current.Branch) && repo.ContainsIn(ctx, "refs/heads/"+current.Branch, target) {
			if err := repo.RemoveBranch(ctx, current.Branch); err != nil {
				return removed, fmt.Errorf("remove merged branch %s: %w", current.Branch, err)
			}
		}
		repos[current.Repository] = true
		removed = append(removed, current.Path)
	}
	return removed, nil
}
