//go:build windows

package proc

import (
	"os"
	"os/exec"
	"path/filepath"
)

// findShell locates sh.exe the same way GitHub CLI does: PATH first, then the
// Git for Windows install next to git.exe. System32\bash.exe is WSL and is
// intentionally ignored.
func findShell() (string, error) {
	shPath, shErr := exec.LookPath("sh")
	if shErr == nil {
		return shPath, nil
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		return "", errShellNotFound(shErr)
	}
	gitDir := filepath.Dir(gitPath)
	for _, rel := range []string{
		filepath.Join("..", "bin", "sh.exe"),
		filepath.Join("..", "usr", "bin", "sh.exe"),
		filepath.Join("..", "apps", "git", "current", "bin", "sh.exe"),
	} {
		candidate := filepath.Clean(filepath.Join(gitDir, rel))
		if _, err := os.Stat(candidate); err == nil {
			return candidate, nil
		}
	}
	return "", errShellNotFound(shErr)
}

func posixShellFlags() []string {
	return []string{"-c"}
}
