package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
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
	if env.ReadOnly {
		return "", &ScopeError{Message: "shell is disabled for read-only workers; use run_check if available"}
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
	stdout, stderr := proc.NewOutput(48_000), proc.NewOutput(16_000)
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err = cmd.Run()
	var b strings.Builder
	fmt.Fprintf(&b, "exit: ")
	if err == nil {
		b.WriteString("0\n")
	} else if cctx.Err() == context.DeadlineExceeded {
		b.WriteString("timeout\n")
	} else if cctx.Err() != nil {
		b.WriteString("cancelled\n")
	} else if ee, ok := err.(*exec.ExitError); ok {
		fmt.Fprintf(&b, "%d\n", ee.ExitCode())
	} else {
		fmt.Fprintf(&b, "error: %v\n", err)
	}
	if text := stdout.String(); text != "" {
		b.WriteString("stdout:\n")
		b.WriteString(text)
		b.WriteString("\n")
	}
	if text := stderr.String(); text != "" {
		b.WriteString("stderr:\n")
		b.WriteString(text)
		b.WriteString("\n")
	}
	return b.String(), nil
}

var gitReadFlag = regexp.MustCompile(`^(--(short|stat|name-only|name-status|oneline|cached|staged|summary|numstat|all|list|show-current|abbrev-ref|porcelain|graph|no-color|patch)|-[pbuav]+|-n[0-9]+|--max-count=[0-9]+|--)$`)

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
	if first[0] == "branch" && !(len(first) == 2 && first[1] == "--show-current") {
		first = append([]string{"branch", "--list"}, first[1:]...)
	}
	for _, arg := range first[1:] {
		if strings.HasPrefix(arg, "-") && !gitReadFlag.MatchString(arg) {
			return "", fmt.Errorf("unsupported read-only git option %q", arg)
		}
	}
	cmd := exec.CommandContext(ctx, "git", append([]string{"--no-pager", "--no-optional-locks", "-c", "core.fsmonitor=false"}, first...)...)
	cmd.Dir = env.Cwd
	out := proc.NewOutput(60_000)
	cmd.Stdout, cmd.Stderr = out, out
	err := cmd.Run()
	if err != nil {
		return out.String(), fmt.Errorf("git: %w", err)
	}
	return out.String(), nil
}
