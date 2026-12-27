package verify

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/proc"
)

const (
	StatusPassed        = "passed"
	StatusFailed        = "failed"
	StatusSkipped       = "skipped"
	StatusUnverified    = "unverified"
	StatusNotApplicable = "not_applicable"

	DefaultTimeout = 5 * time.Minute
)

type Command struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
	TimedOut bool   `json:"timed_out,omitempty"`
	Output   string `json:"output,omitempty"`
}

type Result struct {
	Status          string    `json:"status"`
	RequestedChecks []string  `json:"requested_checks,omitempty"`
	Commands        []Command `json:"executed_checks,omitempty"`
	ManualEvidence  []string  `json:"manual_evidence,omitempty"`
}

func (r Result) OK() bool { return r.Status != StatusFailed }

// Commands returns configured verification commands or detects a default for
// single- and multi-module Go repositories.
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
	var modules []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path != dir {
			name := d.Name()
			if strings.HasPrefix(name, ".") || name == "node_modules" || name == "vendor" || name == "testdata" {
				return filepath.SkipDir
			}
			rel, relErr := filepath.Rel(dir, path)
			if relErr != nil || len(strings.Split(filepath.ToSlash(rel), "/")) > 3 {
				return filepath.SkipDir
			}
			if _, statErr := os.Stat(filepath.Join(path, "go.mod")); statErr == nil {
				modules = append(modules, filepath.ToSlash(rel))
			}
		}
		return nil
	})
	sort.Strings(modules)
	out := make([]string, 0, len(modules))
	for _, module := range modules {
		arg := module
		if strings.ContainsAny(arg, " \t") {
			arg = `"` + arg + `"`
		}
		out = append(out, "go -C "+arg+" test ./...")
	}
	return out
}

// Run executes all trusted verification commands in dir.
func Run(ctx context.Context, cfg *config.Config, dir string) Result {
	commands := Commands(cfg, dir)
	if len(commands) == 0 {
		return Result{Status: StatusUnverified}
	}
	return runCommands(ctx, cfg, dir, commands, commands, nil)
}

// RunForTask separates trusted check references from model/user text that is
// only manual evidence. A check reference is either an exact trusted command
// or check:<1-based index> (or check:<exact command>). Unresolved explicit
// references stop verification with a failure.
func RunForTask(ctx context.Context, cfg *config.Config, dir string, verification []string, research bool) Result {
	trusted := Commands(cfg, dir)
	manual := []string{}
	requested := []string{}
	var commands []string
	seen := map[string]bool{}
	for _, raw := range verification {
		item := strings.TrimSpace(raw)
		if item == "" {
			continue
		}
		if ref, ok := strings.CutPrefix(item, "check:"); ok {
			ref = strings.TrimSpace(ref)
			resolved := ""
			if n, err := strconv.Atoi(ref); err == nil && n >= 1 && n <= len(trusted) {
				resolved = trusted[n-1]
			}
			if resolved == "" {
				for _, candidate := range trusted {
					if candidate == ref {
						resolved = candidate
						break
					}
				}
			}
			requested = append(requested, item)
			if resolved == "" {
				return Result{
					Status: StatusFailed, RequestedChecks: requested, ManualEvidence: manual,
					Commands: []Command{{Command: item, ExitCode: -1, Output: "requested check has no trusted recipe"}},
				}
			}
			if !seen[resolved] {
				seen[resolved] = true
				commands = append(commands, resolved)
			}
			continue
		}
		matched := false
		for _, candidate := range trusted {
			if candidate == item {
				matched = true
				if !seen[candidate] {
					seen[candidate] = true
					commands = append(commands, candidate)
				}
				break
			}
		}
		if matched {
			requested = append(requested, item)
		} else {
			manual = append(manual, item)
		}
	}
	if research {
		return Result{Status: StatusNotApplicable, RequestedChecks: requested, ManualEvidence: manual}
	}
	if len(requested) == 0 && len(commands) == 0 && len(trusted) > 0 {
		commands = append(commands, trusted...)
		requested = append(requested, trusted...)
	}
	if len(commands) == 0 {
		return Result{Status: StatusUnverified, RequestedChecks: requested, ManualEvidence: manual}
	}
	return runCommands(ctx, cfg, dir, commands, requested, manual)
}

func runCommands(ctx context.Context, cfg *config.Config, dir string, commands, requested, manual []string) Result {
	if cfg != nil && cfg.Permissions.Shell == "deny" {
		return Result{Status: StatusFailed, RequestedChecks: requested, ManualEvidence: manual, Commands: []Command{{
			Command: commands[0], ExitCode: -1, Output: "verification blocked: shell is disabled by permissions",
		}}}
	}
	res := Result{Status: StatusPassed, RequestedChecks: requested, ManualEvidence: manual}
	_, gitErr := os.Lstat(filepath.Join(dir, ".git"))
	checkTree := !os.IsNotExist(gitErr)
	failTree := func(reason string) Result {
		res.Status = StatusFailed
		res.Commands = append(res.Commands, Command{Command: "worktree integrity", ExitCode: -1, Output: reason})
		return res
	}
	var before string
	if checkTree {
		var err error
		before, err = treeState(ctx, dir)
		if err != nil {
			return failTree("cannot snapshot worktree: " + err.Error())
		}
	}
	for _, command := range commands {
		item := runCommand(ctx, dir, command)
		res.Commands = append(res.Commands, item)
		if item.ExitCode != 0 || item.TimedOut {
			res.Status = StatusFailed
		}
		if ctx.Err() != nil {
			res.Status = StatusFailed
			break
		}
	}
	if checkTree && ctx.Err() == nil {
		after, err := treeState(ctx, dir)
		if err != nil {
			return failTree("cannot inspect worktree: " + err.Error())
		}
		if before != after {
			return failTree("verification changed HEAD, tracked files or non-ignored artifacts; clean up generated files before retrying")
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
	out := proc.NewOutput(64_000)
	cmd.Stdout, cmd.Stderr = out, out
	runErr := cmd.Run()
	item := Command{Command: command, Output: strings.TrimSpace(out.String())}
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
	if res.Status == "" {
		return ""
	}
	var b strings.Builder
	switch res.Status {
	case StatusSkipped:
		b.WriteString("verification: skipped (no verification commands)\n")
	case StatusUnverified:
		b.WriteString("verification: unverified (no trusted check recipe)\n")
	case StatusNotApplicable:
		b.WriteString("verification: not_applicable\n")
	default:
		fmt.Fprintf(&b, "verification: %s\n", res.Status)
	}
	if len(res.RequestedChecks) > 0 {
		fmt.Fprintf(&b, "requested checks: %s\n", strings.Join(res.RequestedChecks, "; "))
	}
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
	for _, evidence := range res.ManualEvidence {
		fmt.Fprintf(&b, "manual evidence: %s\n", clip(evidence, max))
	}
	return strings.TrimRight(b.String(), "\n")
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	out := proc.NewOutput(max)
	_, _ = out.Write([]byte(s))
	return out.String()
}
