package tools

import (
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

type goCheckTool struct{}

func (goCheckTool) Name() string { return "go_check" }
func (goCheckTool) Spec() llm.Tool {
	return llm.Tool{
		Name:        "go_check",
		Description: "Format changed Go files, run go vet/diagnostics for one package and return a compact diff as one trusted operation. Requires write permission and stays inside write_scope.",
		Parameters: schema(map[string]any{
			"files":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional Go files to format; defaults to changed/untracked Go files"},
			"package": prop("string", "Optional package path for diagnostics, for example ./internal/report"),
			"test":    prop("boolean", "Run go test instead of go vet for the package"),
		}),
	}
}

func (goCheckTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	if err := bound(env); err != nil {
		return "", err
	}
	var in struct {
		Files   []string `json:"files"`
		Package string   `json:"package"`
		Test    bool     `json:"test"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	files := in.Files
	if len(files) == 0 {
		files = changedGoFiles(ctx, env.Cwd)
	}
	var formatted []string
	for _, raw := range files {
		raw = strings.TrimSpace(raw)
		if raw == "" || !strings.HasSuffix(strings.ToLower(raw), ".go") {
			continue
		}
		p, err := safePath(env.Cwd, raw, env.Permissions)
		if err != nil {
			return "", err
		}
		if err := checkWriteScope(env, p); err != nil {
			return "", err
		}
		if _, err := exec.LookPath("gofmt"); err == nil {
			cmd := exec.CommandContext(ctx, "gofmt", "-w", p)
			if out, err := cmd.CombinedOutput(); err != nil {
				return string(out), fmt.Errorf("gofmt %s: %w: %s", raw, err, strings.TrimSpace(string(out)))
			}
		}
		formatted = append(formatted, raw)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "gofmt: %d file(s) checked%s\n", len(formatted), suffixFiles(formatted))
	if pkg := strings.TrimSpace(in.Package); pkg != "" {
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		argsText := "go vet " + pkg
		if in.Test {
			argsText = "go test " + pkg
		}
		cmd, err := proc.Command(checkCtx, env.Cwd, argsText)
		if err != nil {
			return out.String(), err
		}
		o := proc.NewOutput(24_000)
		cmd.Stdout, cmd.Stderr = o, o
		err = cmd.Run()
		fmt.Fprintf(&out, "%s:\n%s\n", argsText, strings.TrimSpace(o.String()))
		if checkCtx.Err() != nil {
			return out.String(), checkCtx.Err()
		}
		var exit *exec.ExitError
		if err != nil && !strings.Contains(fmt.Sprint(err), "exit status") {
			var ok bool
			if !errorsAsExit(err, &exit) && !ok {
				return out.String(), err
			}
		}
		if err != nil {
			return out.String(), fmt.Errorf("%s failed: %w", argsText, err)
		}
	}
	// Return a compact diff instead of the model running another shell command.
	if diff := gitCompactDiff(ctx, env.Cwd); diff != "" {
		out.WriteString("diff:\n")
		out.WriteString(clip(diff, 12_000))
	}
	return strings.TrimSpace(out.String()), nil
}

func errorsAsExit(err error, target **exec.ExitError) bool {
	if ee, ok := err.(*exec.ExitError); ok {
		*target = ee
		return true
	}
	return false
}

func suffixFiles(files []string) string {
	if len(files) == 0 {
		return ""
	}
	return ": " + strings.Join(files, ", ")
}

func changedGoFiles(ctx context.Context, cwd string) []string {
	seen := map[string]bool{}
	var out []string
	for _, args := range [][]string{
		{"-C", cwd, "diff", "--name-only", "HEAD", "--"},
		{"-C", cwd, "ls-files", "--others", "--exclude-standard"},
	} {
		cmd := exec.CommandContext(ctx, "git", args...)
		raw, err := cmd.Output()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimSpace(filepath.ToSlash(line))
			if line != "" && strings.HasSuffix(strings.ToLower(line), ".go") && !seen[line] {
				seen[line] = true
				out = append(out, line)
			}
		}
	}
	return out
}

func gitCompactDiff(ctx context.Context, cwd string) string {
	stat := exec.CommandContext(ctx, "git", "-C", cwd, "diff", "--stat", "--", ".")
	statOut, _ := stat.Output()
	patch := exec.CommandContext(ctx, "git", "-C", cwd, "diff", "--no-color", "--unified=2", "--", ".")
	patchOut, _ := patch.Output()
	if len(strings.TrimSpace(string(patchOut))) > 12_000 {
		return strings.TrimSpace(string(statOut))
	}
	return strings.TrimSpace(string(statOut) + "\n" + string(patchOut))
}
