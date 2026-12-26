package gitx

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type Repo struct {
	Dir string
}

func (r Repo) git(ctx context.Context, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = r.Dir
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
	}
	return out.String(), nil
}

func (r Repo) IsRepo(ctx context.Context) bool {
	_, err := r.git(ctx, "rev-parse", "--is-inside-work-tree")
	return err == nil
}

func (r Repo) Head(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "rev-parse", "HEAD")
	return strings.TrimSpace(out), err
}

// MatchesAttempt identifies the commit made between recording an intent
// and saving the resulting SHA. Never infer ownership from a branch alone.
func (r Repo) MatchesAttempt(ctx context.Context, head, parent, attempt string) (bool, error) {
	out, err := r.git(ctx, "show", "-s", "--format=%P%n%B", head)
	if err != nil {
		return false, err
	}
	parents, message, _ := strings.Cut(out, "\n")
	return parents == parent && strings.HasSuffix(strings.TrimSpace(message), "\n\nConclave-Attempt: "+attempt), nil
}

func (r Repo) Dirty(ctx context.Context) (bool, error) {
	out, err := r.StatusPorcelain(ctx)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(out) != "", nil
}

func (r Repo) StatusPorcelain(ctx context.Context) (string, error) {
	return r.git(ctx, "status", "--porcelain", "--untracked-files=all")
}

// Snapshot creates a hidden commit of the current working tree, including
// untracked files, without modifying the real index or working tree.
func (r Repo) Snapshot(ctx context.Context) (string, error) {
	dirty, err := r.Dirty(ctx)
	if err != nil {
		return "", err
	}
	if !dirty {
		return r.Head(ctx)
	}
	head, err := r.Head(ctx)
	if err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp("", "conclave-index-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	tmp.Close()
	os.Remove(tmpPath)
	defer os.Remove(tmpPath)
	env := append(os.Environ(),
		"GIT_INDEX_FILE="+tmpPath,
		"GIT_AUTHOR_NAME=conclave", "GIT_AUTHOR_EMAIL=conclave@localhost",
		"GIT_COMMITTER_NAME=conclave", "GIT_COMMITTER_EMAIL=conclave@localhost",
	)
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = r.Dir
		cmd.Env = env
		var out, errb bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errb
		if err := cmd.Run(); err != nil {
			return out.String(), fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(errb.String()))
		}
		return out.String(), nil
	}
	if _, err := run("read-tree", head); err != nil {
		return "", err
	}
	if _, err := run("add", "-A", "--", ".", ":(exclude).conclave"); err != nil {
		return "", err
	}
	tree, err := run("write-tree")
	if err != nil {
		return "", err
	}
	headTree, err := r.git(ctx, "rev-parse", head+"^{tree}")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(tree) == strings.TrimSpace(headTree) {
		return head, nil
	}
	commit, err := run("commit-tree", strings.TrimSpace(tree), "-p", head, "-m", "conclave: workspace snapshot")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(commit), nil
}

// Worktree describes one entry from `git worktree list --porcelain`.
type Worktree struct {
	Path   string
	Head   string
	Branch string
	Bare   bool
}

// Worktrees returns the worktrees registered with the repository.
func (r Repo) Worktrees(ctx context.Context) ([]Worktree, error) {
	out, err := r.git(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return nil, err
	}
	var result []Worktree
	var current *Worktree
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			if current != nil && current.Path != "" {
				result = append(result, *current)
				current = nil
			}
			continue
		}
		if current == nil {
			current = &Worktree{}
		}
		switch {
		case strings.HasPrefix(line, "worktree "):
			current.Path = filepath.Clean(strings.TrimPrefix(line, "worktree "))
		case strings.HasPrefix(line, "HEAD "):
			current.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			current.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "bare":
			current.Bare = true
		}
	}
	if current != nil && current.Path != "" {
		result = append(result, *current)
	}
	return result, nil
}

func (r Repo) WorktreeAdd(ctx context.Context, dir, branch, base string) error {
	_, err := r.git(ctx, "worktree", "add", "-b", branch, dir, base)
	return err
}

func (r Repo) WorktreeAddDetached(ctx context.Context, dir, base string) error {
	_, err := r.git(ctx, "worktree", "add", "--detach", dir, base)
	return err
}

func (r Repo) RevParse(ctx context.Context, rev string) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--verify", rev)
	return strings.TrimSpace(out), err
}

func (r Repo) BranchHead(ctx context.Context, branch string) (string, error) {
	return r.RevParse(ctx, "refs/heads/"+branch)
}

func (r Repo) WorktreeRemove(ctx context.Context, dir string, force bool) error {
	args := []string{"worktree", "remove"}
	if force {
		args = append(args, "--force")
	}
	args = append(args, dir)
	_, err := r.git(ctx, args...)
	return err
}

func (r Repo) PruneWorktrees(ctx context.Context) error {
	_, err := r.git(ctx, "worktree", "prune")
	return err
}

func (r Repo) CommitAll(ctx context.Context, message string) (string, error) {
	return r.CommitScoped(ctx, message, nil)
}

func (r Repo) ChangedFrom(ctx context.Context, base string) ([]string, error) {
	out, err := r.git(ctx, "diff", "--name-only", base)
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if p := strings.TrimSpace(line); p != "" {
			paths = append(paths, filepath.ToSlash(p))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func (r Repo) Untracked(ctx context.Context) ([]string, error) {
	out, err := r.git(ctx, "ls-files", "--others", "--exclude-standard")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if p := strings.TrimSpace(line); p != "" {
			paths = append(paths, filepath.ToSlash(p))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func (r Repo) ResetMixed(ctx context.Context, base string) error {
	_, err := r.git(ctx, "reset", "--mixed", base)
	return err
}

func (r Repo) ResetHard(ctx context.Context, base string) error {
	if _, err := r.git(ctx, "reset", "--hard", base); err != nil {
		return err
	}
	_, err := r.git(ctx, "clean", "-fd")
	return err
}

func (r Repo) RestorePaths(ctx context.Context, base string, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"checkout", base, "--"}, paths...)
	_, err := r.git(ctx, args...)
	return err
}

func (r Repo) RemoveUntracked(ctx context.Context, paths []string) error {
	if len(paths) == 0 {
		return nil
	}
	args := append([]string{"clean", "-f", "--"}, paths...)
	_, err := r.git(ctx, args...)
	return err
}

func PathInScopes(rel string, scopes []string) bool {
	return pathInScope(rel, scopes)
}

// DiscardOutsideScopes restores or removes working tree changes whose paths
// are not allowed by scopes. Read-only tasks discard every change. It returns
// the paths that were discarded, if any.
func (r Repo) DiscardOutsideScopes(ctx context.Context, base string, scopes []string, readOnly bool) ([]string, error) {
	if base == "" {
		return nil, nil
	}
	if readOnly {
		changed, _ := r.ChangedFrom(ctx, base)
		untracked, _ := r.Untracked(ctx)
		if err := r.ResetHard(ctx, base); err != nil {
			return nil, err
		}
		discarded := append(changed, untracked...)
		sort.Strings(discarded)
		return discarded, nil
	}
	if len(scopes) == 0 {
		return nil, nil
	}
	if err := r.ResetMixed(ctx, base); err != nil {
		return nil, err
	}
	changed, err := r.ChangedFrom(ctx, base)
	if err != nil {
		return nil, err
	}
	var restore []string
	for _, p := range changed {
		if !pathInScope(p, scopes) {
			restore = append(restore, p)
		}
	}
	if err := r.RestorePaths(ctx, base, restore); err != nil {
		return nil, err
	}
	untracked, err := r.Untracked(ctx)
	if err != nil {
		return nil, err
	}
	var remove []string
	for _, p := range untracked {
		if !pathInScope(p, scopes) {
			remove = append(remove, p)
		}
	}
	if err := r.RemoveUntracked(ctx, remove); err != nil {
		return nil, err
	}
	discarded := append(restore, remove...)
	sort.Strings(discarded)
	return discarded, nil
}

// CommitScoped commits only changes whose paths are allowed by scopes. An
// empty scope list preserves CommitAll behavior. Build artifacts or temporary
// files outside the task write scope are left uncommitted.
func (r Repo) CommitScoped(ctx context.Context, message string, scopes []string) (string, error) {
	if len(scopes) == 0 {
		if _, err := r.git(ctx, "add", "-A"); err != nil {
			return "", err
		}
		staged, err := r.git(ctx, "status", "--porcelain")
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(staged) == "" {
			return r.Head(ctx)
		}
		if _, err := r.git(ctx, "commit", "--no-gpg-sign", "-m", message); err != nil {
			return "", err
		}
		return r.Head(ctx)
	}
	paths := map[string]bool{}
	if out, err := r.git(ctx, "diff", "--name-only", "HEAD"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if p := strings.TrimSpace(line); p != "" {
				paths[filepath.ToSlash(p)] = true
			}
		}
	}
	if out, err := r.git(ctx, "ls-files", "--others", "--exclude-standard"); err == nil {
		for _, line := range strings.Split(out, "\n") {
			if p := strings.TrimSpace(line); p != "" {
				paths[filepath.ToSlash(p)] = true
			}
		}
	}
	var allowed []string
	for p := range paths {
		if pathInScope(p, scopes) {
			allowed = append(allowed, p)
		}
	}
	if len(allowed) == 0 {
		return r.Head(ctx)
	}
	sort.Strings(allowed)
	args := append([]string{"add", "--"}, allowed...)
	if _, err := r.git(ctx, args...); err != nil {
		return "", err
	}
	staged, err := r.git(ctx, "diff", "--cached", "--name-only")
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(staged) == "" {
		return r.Head(ctx)
	}
	if _, err := r.git(ctx, "commit", "--no-gpg-sign", "-m", message); err != nil {
		return "", err
	}
	return r.Head(ctx)
}

func pathInScope(rel string, scopes []string) bool {
	rel = filepath.ToSlash(rel)
	for _, raw := range scopes {
		scope := strings.TrimSpace(filepath.ToSlash(raw))
		if scope == "" {
			continue
		}
		scope = strings.TrimPrefix(scope, "./")
		scope = strings.TrimSuffix(scope, "/")
		if strings.ContainsAny(scope, "*?[") {
			if ok, _ := filepath.Match(scope, rel); ok {
				return true
			}
			if ok, _ := filepath.Match(scope+"/*", rel); ok {
				return true
			}
			continue
		}
		if rel == scope || strings.HasPrefix(rel, scope+"/") {
			return true
		}
	}
	return false
}

func (r Repo) Merge(ctx context.Context, branch, message string) error {
	cmd := exec.CommandContext(ctx, "git", "merge", "--no-ff", "--no-gpg-sign", branch, "-m", message)
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		_, _ = r.git(ctx, "merge", "--abort")
		return fmt.Errorf("git merge %s: %w: %s", branch, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// MergeConclave is used for temporary verification merges where no user
// identity may be configured.
func (r Repo) MergeConclave(ctx context.Context, branch, message string) error {
	cmd := exec.CommandContext(ctx, "git", "-c", "user.name=conclave", "-c", "user.email=conclave@localhost", "merge", "--no-ff", "--no-gpg-sign", branch, "-m", message)
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		_, _ = r.git(ctx, "merge", "--abort")
		return fmt.Errorf("git merge %s: %w: %s", branch, err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (r Repo) Diff(ctx context.Context, base string) (string, error) {
	out, err := r.git(ctx, "diff", "--stat", "--patch", base)
	return out, err
}

// A task can leave HEAD at its starting point or produce multiple commits.
// Compare the two recorded trees, independent of the current checkout.
func (r Repo) commitDiff(ctx context.Context, base, head, format string) (string, error) {
	if base == "" || head == "" {
		return "", fmt.Errorf("both base and result commits are required")
	}
	if base == head {
		return "", nil
	}
	return r.git(ctx, "diff", "--no-ext-diff", "--no-textconv", format, "--end-of-options", base, head, "--")
}

func (r Repo) DiffFiles(ctx context.Context, base, head string) ([]string, error) {
	out, err := r.commitDiff(ctx, base, head, "--name-only")
	if err != nil {
		return nil, err
	}
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if p := strings.TrimSpace(line); p != "" {
			paths = append(paths, filepath.ToSlash(p))
		}
	}
	sort.Strings(paths)
	return paths, nil
}

func (r Repo) DiffStat(ctx context.Context, base, head string) (string, error) {
	return r.commitDiff(ctx, base, head, "--stat")
}

func (r Repo) DiffPatch(ctx context.Context, base, head string) (string, error) {
	return r.commitDiff(ctx, base, head, "--patch")
}

func (r Repo) CheckoutMerge(ctx context.Context, branch string) error {
	dirty, err := r.Dirty(ctx)
	if err != nil {
		return err
	}
	if dirty {
		return fmt.Errorf("workspace has uncommitted changes; commit or stash them before /apply")
	}
	cmd := exec.CommandContext(ctx, "git", "merge", "--no-ff", "--no-gpg-sign", branch, "-m", "conclave: apply "+branch)
	cmd.Dir = r.Dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		_, _ = r.git(ctx, "merge", "--abort")
		text := strings.TrimSpace(string(out))
		if strings.Contains(text, "CONFLICT") || strings.Contains(text, "Automatic merge failed") {
			return fmt.Errorf("merge conflict applying %s: %s", branch, text)
		}
		return fmt.Errorf("git merge %s: %w: %s", branch, err, text)
	}
	return nil
}

// PreviewMerge merges branch into a detached copy of targetSHA without
// touching the user's worktree and reports files, conflicts and diff.
func (r Repo) PreviewMerge(ctx context.Context, targetSHA, branch string) ([]string, []string, string, error) {
	parent, err := os.MkdirTemp("", "conclave-preview-*")
	if err != nil {
		return nil, nil, "", err
	}
	defer os.RemoveAll(parent)
	dir := filepath.Join(parent, "work")
	if err := r.WorktreeAddDetached(ctx, dir, targetSHA); err != nil {
		return nil, nil, "", err
	}
	defer func() {
		_ = r.WorktreeRemove(context.Background(), dir, true)
		_ = r.PruneWorktrees(context.Background())
	}()
	wt := Repo{Dir: dir}
	mergeArgs := []string{"-c", "user.name=conclave", "-c", "user.email=conclave@localhost", "merge", "--no-ff", "--no-gpg-sign", "--no-commit", branch}
	mergeOut, mergeErr := wt.git(ctx, mergeArgs...)
	conflicts := splitGitLines(func() string { out, _ := wt.git(ctx, "diff", "--name-only", "--diff-filter=U"); return out }())
	files := splitGitLines(func() string { out, _ := wt.git(ctx, "diff", "--name-only", targetSHA); return out }())
	diff, _ := wt.git(ctx, "diff", "--no-color", targetSHA)
	_, _ = wt.git(ctx, "merge", "--abort")
	if mergeErr != nil {
		if len(conflicts) > 0 {
			return files, conflicts, diff, nil
		}
		return nil, nil, "", fmt.Errorf("%w: %s", mergeErr, strings.TrimSpace(mergeOut))
	}
	return files, conflicts, diff, nil
}

func splitGitLines(out string) []string {
	var paths []string
	for _, line := range strings.Split(out, "\n") {
		if p := strings.TrimSpace(line); p != "" {
			paths = append(paths, filepath.ToSlash(p))
		}
	}
	sort.Strings(paths)
	return paths
}

func (r Repo) BranchExists(ctx context.Context, branch string) bool {
	_, err := r.git(ctx, "rev-parse", "--verify", branch)
	return err == nil
}

func (r Repo) RemoveBranch(ctx context.Context, branch string) error {
	_, err := r.git(ctx, "branch", "-D", branch)
	return err
}

func (r Repo) TopLevel(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--show-toplevel")
	return strings.TrimSpace(out), err
}

func Cwd() string {
	cwd, err := os.Getwd()
	if err != nil {
		return "."
	}
	return cwd
}

// DiscoverRepos returns the workspace root when it is a git repository, or
// immediate child directories that are repositories. Group workspaces often
// contain several independent projects rather than one repository at the root.
func DiscoverRepos(ctx context.Context, root string) []string {
	if (Repo{Dir: root}).IsRepo(ctx) {
		return []string{root}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var repos []string
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(root, entry.Name())
		if (Repo{Dir: path}).IsRepo(ctx) {
			repos = append(repos, path)
		}
	}
	return repos
}

// ResolveRepo chooses the repository for a task. Hints are usually write
// scopes, component and task text; the first unique directory match wins.
func ResolveRepo(ctx context.Context, root string, hints ...string) (string, error) {
	repos := DiscoverRepos(ctx, root)
	if len(repos) == 0 {
		return "", fmt.Errorf("no git repository found in workspace %s or its immediate subdirectories", root)
	}
	if len(repos) == 1 {
		return repos[0], nil
	}
	best := ""
	bestScore := -1
	for hintIndex, hint := range hints {
		h := filepath.ToSlash(strings.TrimSpace(strings.ToLower(hint)))
		if h == "" {
			continue
		}
		// Earlier hints are stronger (write scope, component, title, text).
		weight := len(hints) - hintIndex
		for _, repo := range repos {
			for _, alias := range repoAliases(filepath.Base(repo)) {
				idx := wordIndex(h, alias)
				if idx < 0 {
					continue
				}
				score := weight*1_000_000_000 - idx*1000 + len(alias)
				if score > bestScore {
					best, bestScore = repo, score
				}
			}
		}
	}
	if best != "" {
		return best, nil
	}
	return repos[0], nil
}

// repoAliases lets a task refer to "node-go" for a repository named
// "liberator-node-go" without relying on the common project prefix.
func repoAliases(name string) []string {
	name = strings.ToLower(name)
	parts := strings.Split(name, "-")
	aliasSet := map[string]bool{name: true}
	for i := 1; i < len(parts); i++ {
		alias := strings.Join(parts[i:], "-")
		if len(alias) >= 3 {
			aliasSet[alias] = true
		}
	}
	out := make([]string, 0, len(aliasSet))
	for alias := range aliasSet {
		out = append(out, alias)
	}
	return out
}

func wordIndex(haystack, needle string) int {
	if needle == "" {
		return -1
	}
	offset := 0
	for {
		idx := strings.Index(haystack[offset:], needle)
		if idx < 0 {
			return -1
		}
		idx += offset
		beforeOK := idx == 0 || !isWordByte(haystack[idx-1])
		end := idx + len(needle)
		afterOK := end == len(haystack) || !isWordByte(haystack[end])
		if beforeOK && afterOK {
			return idx
		}
		offset = idx + 1
	}
}

func isWordByte(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

func (r Repo) CurrentBranch(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--abbrev-ref", "HEAD")
	return strings.TrimSpace(out), err
}

func (r Repo) HasCommit(ctx context.Context, hash string) bool {
	_, err := r.git(ctx, "cat-file", "-e", hash+"^{commit}")
	return err == nil
}

func (r Repo) Contains(ctx context.Context, ref string) bool {
	return r.ContainsIn(ctx, ref, "HEAD")
}

// ContainsIn reports whether ref is an ancestor of target.
func (r Repo) ContainsIn(ctx context.Context, ref, target string) bool {
	_, err := r.git(ctx, "merge-base", "--is-ancestor", ref, target)
	return err == nil
}
