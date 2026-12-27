package gitx

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/texhik/conclave/internal/pathx"
)

// CommonDir returns the absolute shared Git directory (the main .git folder
// for linked worktrees).
func (r Repo) CommonDir(ctx context.Context) (string, error) {
	out, err := r.git(ctx, "rev-parse", "--git-common-dir")
	if err != nil {
		return "", err
	}
	p := strings.TrimSpace(out)
	if p == "" {
		return "", nil
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(r.Dir, p)
	}
	return pathx.Clean(p), nil
}

// WorktreeOwnedBy reports whether dir is a valid linked worktree of root.
// Copied worktrees can keep a .git pointer to the old repository; checking the
// common Git directory prevents resuming commands through that stale pointer.
func WorktreeOwnedBy(ctx context.Context, root Repo, dir string) bool {
	if !pathx.IsAbs(dir) || !pathx.Within(root.Dir, dir) {
		return false
	}
	wt := Repo{Dir: dir}
	top, err := wt.TopLevel(ctx)
	if err != nil || !pathx.Same(pathx.Clean(top), dir) {
		return false
	}
	rootCommon, err := root.CommonDir(ctx)
	if err != nil {
		return false
	}
	wtCommon, err := wt.CommonDir(ctx)
	if err != nil || !pathx.Same(rootCommon, wtCommon) {
		return false
	}
	return true
}
