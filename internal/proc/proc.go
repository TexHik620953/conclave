package proc

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const waitDelay = 2 * time.Second

// Command returns a shell invocation for command. The child is isolated from
// the parent process group so cancellation can stop the whole tree.
func Command(ctx context.Context, dir, command string) (*exec.Cmd, error) {
	bin, args, err := invocation(command)
	if err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = dir
	isolate(cmd)
	cmd.Cancel = func() error { return Kill(cmd) }
	cmd.WaitDelay = waitDelay
	return cmd, nil
}

// Kill terminates cmd and its descendants.
func Kill(cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return killTree(cmd.Process)
}

func invocation(command string) (string, []string, error) {
	bin, err := lookShell()
	if err != nil {
		return "", nil, err
	}
	return bin, shellArgs(bin, command), nil
}

func lookShell() (string, error) {
	if bin := strings.TrimSpace(os.Getenv("CONCLAVE_SHELL")); bin != "" {
		return bin, nil
	}
	return findShell()
}

func shellArgs(bin, command string) []string {
	base := strings.ToLower(filepath.Base(bin))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "powershell", "pwsh":
		return []string{"-NoProfile", "-NonInteractive", "-Command", command}
	case "cmd":
		return []string{"/C", command}
	default:
		return append(posixShellFlags(), command)
	}
}

func errShellNotFound(err error) error {
	if err == nil {
		err = exec.ErrNotFound
	}
	return fmt.Errorf("shell not found: %w", err)
}
