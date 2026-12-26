package conclave

import (
	"fmt"
	"strings"

	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/pathx"
)

// validateRunWorkspacePaths rejects resuming a run whose persisted worktree or
// integration paths point outside the workspace that is open now. This is the
// guard for copied databases and moved project folders.
func validateRunWorkspacePaths(run *domain.Run, cwd string) error {
	if run == nil {
		return nil
	}
	check := func(kind, path string) error {
		path = strings.TrimSpace(path)
		if path == "" {
			return nil
		}
		if !pathx.IsAbs(path) || cwd == "" || !pathx.Within(cwd, path) {
			return fmt.Errorf("run %s %q is outside the current workspace %q; start a new run instead of resuming old paths", kind, path, cwd)
		}
		return nil
	}
	if err := check("run directory", run.RunDir); err != nil {
		return err
	}
	if err := check("integration worktree", run.IntegrationDir); err != nil {
		return err
	}
	for _, task := range run.Tasks {
		if err := check("task "+task.ID+" worktree", task.Worktree); err != nil {
			return err
		}
	}
	return nil
}
