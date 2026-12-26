package verify

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/proc"
)

const (
	StatusPassed  = "passed"
	StatusFailed  = "failed"
	StatusSkipped = "skipped"

	DefaultTimeout = 5 * time.Minute
)

type Command struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Output   string `json:"output,omitempty"`
}

type Result struct {
	Status   string    `json:"status"`
	Commands []Command `json:"commands,omitempty"`
}

func (r Result) OK() bool { return r.Status != StatusFailed }

// Commands returns configured verification commands or detects a default for
// Go repositories.
func Commands(cfg *config.Config, dir string) []string {
	if cfg != nil {
		var out []string
		for _, command := range cfg.Verification.Commands {
			if command = strings.TrimSpace(command); command != "" {
				out = append(out, command)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
		return []string{"go test ./..."}
	}
	return nil
}

// Run executes the configured verification commands in dir.
func Run(ctx context.Context, cfg *config.Config, dir string) Result {
	commands := Commands(cfg, dir)
	if len(commands) == 0 {
		return Result{Status: StatusSkipped}
	}
	res := Result{Status: StatusPassed}
	for _, command := range commands {
		item := runCommand(ctx, dir, command)
		res.Commands = append(res.Commands, item)
		if item.ExitCode != 0 || item.TimedOut {
			res.Status = StatusFailed
		}
		if ctx.Err() != nil {
			break
		}
	}
	return res
}

func runCommand(ctx context.Context, dir, command string) Command {
	timeout := DefaultTimeout
	if raw := strings.TrimSpace(os.Getenv("CONCLAVE_VERIFY_TIMEOUT")); raw != "" {
		if d, err := time.ParseDuration(raw); err == nil && d > 0 {
			timeout = d
		}
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd, err := proc.Command(cctx, dir, command)
	if err != nil {
		return Command{Command: command, ExitCode: -1, Output: err.Error()}
	}
	out, runErr := cmd.CombinedOutput()
	item := Command{Command: command, Output: strings.TrimSpace(string(out))}
	if runErr == nil {
		return item
	}
	if errors.Is(cctx.Err(), context.DeadlineExceeded) {
		item.TimedOut = true
		item.ExitCode = -1
		if item.Output != "" {
			item.Output += "\n"
		}
		item.Output += fmt.Sprintf("verification timed out after %s", timeout)
		return item
	}
	var exitErr *exec.ExitError
	if errors.As(runErr, &exitErr) {
		item.ExitCode = exitErr.ExitCode()
	} else {
		item.ExitCode = -1
		if item.Output != "" {
			item.Output += "\n"
		}
		item.Output += runErr.Error()
	}
	return item
}

// Format renders a compact human-readable report for review evidence and retry
// feedback.
func Format(res Result, max int) string {
	if max <= 0 {
		max = 12000
	}
	switch res.Status {
	case StatusSkipped:
		return "verification: skipped (no verification commands)"
	case "":
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "verification: %s\n", res.Status)
	for _, c := range res.Commands {
		switch {
		case c.TimedOut:
			fmt.Fprintf(&b, "- %s: timed out\n", c.Command)
		case c.ExitCode == 0:
			fmt.Fprintf(&b, "- %s: exit 0\n", c.Command)
		default:
			fmt.Fprintf(&b, "- %s: exit %d\n", c.Command, c.ExitCode)
		}
		if text := strings.TrimSpace(c.Output); text != "" {
			text = clip(text, max)
			for _, line := range strings.Split(text, "\n") {
				b.WriteString("  ")
				b.WriteString(line)
				b.WriteString("\n")
			}
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n...[truncated %d bytes]", len(s)-max)
}
