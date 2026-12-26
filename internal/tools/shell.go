package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/proc"
)

type shellTool struct{}

func (shellTool) Name() string { return "shell" }
func (shellTool) Spec() llm.Tool {
	return llm.Tool{Name: "shell", Description: "Run a shell command in the workspace. Returns stdout, stderr and exit code.",
		Parameters: schema(map[string]any{
			"command": prop("string", "Shell command"),
			"timeout": prop("integer", "Timeout in seconds, default 120"),
		}, "command")}
}
func (shellTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	if env.Mode == "plan" {
		return "", fmt.Errorf("shell is disabled in plan mode")
	}
	if env.Permissions.Shell == "deny" {
		return "", fmt.Errorf("shell is disabled by permissions")
	}
	var in struct {
		Command string `json:"command"`
		Timeout int    `json:"timeout"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	if strings.TrimSpace(in.Command) == "" {
		return "", fmt.Errorf("command is empty")
	}
	if env.ReadOnly && !shellAllowedReadOnly(in.Command) {
		return "", &ScopeError{Message: "shell is read-only for this role; refusing a command that may modify files: " + clip(in.Command, 160) + ". Run tests or inspect files only, and report defects instead of fixing them."}
	}
	if in.Timeout <= 0 {
		in.Timeout = 120
	}
	if in.Timeout > 600 {
		in.Timeout = 600
	}
	cctx, cancel := context.WithTimeout(ctx, time.Duration(in.Timeout)*time.Second)
	defer cancel()
	cmd, err := proc.Command(cctx, env.Cwd, in.Command)
	if err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err = cmd.Run()
	var b strings.Builder
	fmt.Fprintf(&b, "exit: ")
	if err == nil {
		b.WriteString("0\n")
	} else if ee, ok := err.(*exec.ExitError); ok {
		fmt.Fprintf(&b, "%d\n", ee.ExitCode())
	} else if cctx.Err() == context.DeadlineExceeded {
		b.WriteString("timeout\n")
	} else {
		fmt.Fprintf(&b, "error: %v\n", err)
	}
	if stdout.Len() > 0 {
		b.WriteString("stdout:\n")
		b.WriteString(clip(stdout.String(), 48_000))
		b.WriteString("\n")
	}
	if stderr.Len() > 0 {
		b.WriteString("stderr:\n")
		b.WriteString(clip(stderr.String(), 16_000))
		b.WriteString("\n")
	}
	return b.String(), nil
}

func shellAllowedReadOnly(command string) bool {
	command = strings.TrimSpace(command)
	if command == "" {
		return false
	}
	command = strings.ReplaceAll(command, "2>/dev/null", "")
	command = strings.ReplaceAll(command, "2>&1", "")
	command, ok := stripSafeTempRedirects(command)
	if !ok {
		return false
	}
	normalized := strings.NewReplacer("&&", "\n", "||", "\n", ";", "\n", "|", "\n").Replace(command)
	for _, segment := range strings.Split(normalized, "\n") {
		fields := strings.Fields(strings.TrimSpace(segment))
		if len(fields) == 0 {
			continue
		}
		if readOnlyShellSegment(fields) {
			continue
		}
		name := strings.ToLower(filepath.Base(fields[0]))
		switch name {
		case "echo", "printf", "mktemp":
			continue
		case "go":
			if len(fields) < 2 {
				return false
			}
			switch fields[1] {
			case "test", "run", "vet", "list", "build", "version", "env", "doc":
			default:
				return false
			}
		case "npm", "pnpm", "yarn":
			if len(fields) < 2 || (fields[1] != "test" && fields[1] != "t") {
				return false
			}
		case "make":
			if len(fields) < 2 || fields[1] != "test" {
				return false
			}
		case "pytest", "ctest":
		case "mkdir", "touch", "rm", "rmdir":
			if !argsOutsideRepo(fields[1:]) {
				return false
			}
		default:
			return false
		}
	}
	return true
}

func readOnlyShellSegment(fields []string) bool {
	if len(fields) == 0 {
		return false
	}
	name := strings.ToLower(filepath.Base(fields[0]))
	switch name {
	case "cd", "pwd", "ls", "cat", "head", "tail", "grep", "egrep", "rg", "find", "wc", "sort", "uniq", "cut", "awk", "jq", "stat", "file", "readlink", "realpath", "tree", "du", "df", "test", "true", "false":
	case "sed":
		joined := " " + strings.Join(fields[1:], " ") + " "
		if strings.Contains(joined, " -i ") || strings.Contains(joined, " --in-place") {
			return false
		}
	case "git":
		if len(fields) < 2 {
			return false
		}
		switch fields[1] {
		case "status", "log", "show", "diff", "rev-parse", "ls-tree", "ls-files", "branch", "merge-base", "grep", "blame", "describe", "tag":
		default:
			return false
		}
	default:
		return false
	}
	joined := " " + strings.Join(fields[1:], " ") + " "
	if name == "find" && (strings.Contains(joined, " -delete ") || strings.Contains(joined, " -exec ") || strings.Contains(joined, " -execdir ")) {
		return false
	}
	if name == "awk" && strings.Contains(joined, "system(") {
		return false
	}
	return true
}

type gitTool struct{}

func (gitTool) Name() string { return "git" }
func (gitTool) Spec() llm.Tool {
	return llm.Tool{Name: "git", Description: "Run a read-only git command such as status, diff, log or show.",
		Parameters: schema(map[string]any{"args": prop("string", "Arguments after `git`, e.g. status --short")}, "args")}
}
func (gitTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Args string `json:"args"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	allowed := []string{"status", "diff", "log", "show", "rev-parse", "branch", "ls-files"}
	first := strings.Fields(in.Args)
	if len(first) == 0 {
		return "", fmt.Errorf("git args are empty")
	}
	ok := false
	for _, a := range allowed {
		if first[0] == a {
			ok = true
		}
	}
	if !ok {
		return "", fmt.Errorf("git subcommand %q is not allowed", first[0])
	}
	cmd := exec.CommandContext(ctx, "git", first...)
	cmd.Dir = env.Cwd
	out, err := cmd.CombinedOutput()
	if err != nil {
		return string(out), fmt.Errorf("git: %w", err)
	}
	return clip(string(out), 60_000), nil
}
