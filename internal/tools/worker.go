package tools

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
	"github.com/texhik/conclave/internal/proc"
	"github.com/texhik/conclave/internal/verify"
)

// WorkerRegistry is built once per attempt. Fixtures never cross attempts.
func WorkerRegistry(cfg *config.Config, w config.WorkerConfig, dir string) *Registry {
	access := w.Access(cfg.Permissions)
	reg := Builtins()
	if access != config.Write {
		reg = ReadOnly()
	}
	if len(w.Tools) > 0 {
		reg = reg.Only(w.Tools...)
	}
	if cfg.Permissions.Shell == "deny" {
		reg = reg.Without("shell", "go_check")
	}
	if access != config.Write {
		reg = reg.Without("go_check")
	}
	// Reading a Go symbol is read-only and safe for every role.
	reg.Add(readSymbolTool{})
	if access == config.Write && cfg.Permissions.Shell != "deny" {
		reg.Add(goCheckTool{})
	}
	reg.Add(ProjectMapTool())
	AddWebTools(reg, cfg.Search)
	if access == config.Verify {
		if commands := verify.Commands(cfg, dir); len(commands) > 0 {
			f := &fixtures{data: map[string]string{}}
			reg.Add(f)
			reg.Add(checkTool{commands, f})
		}
	}
	return reg
}

type fixtures struct {
	mu   sync.Mutex
	data map[string]string
}

func (*fixtures) Name() string { return "create_fixture" }
func (f *fixtures) Spec() llm.Tool {
	return llm.Tool{Name: f.Name(), Description: "Store text for run_check stdin. Returns an attempt-local fixture_id. Maximum 64 KiB.", Parameters: schema(map[string]any{"content": prop("string", "Exact stdin text")}, "content")}
}
func (f *fixtures) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Content *string `json:"content"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	if in.Content == nil || len(*in.Content) > 65536 {
		return "", fmt.Errorf("fixture requires content up to 64 KiB")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.data) >= 16 {
		return "", fmt.Errorf("fixture limit reached")
	}
	id := rand.Text()
	f.data[id] = *in.Content
	return id, nil
}

type checkTool struct {
	commands []string
	f        *fixtures
}

func (checkTool) Name() string { return "run_check" }
func (t checkTool) Spec() llm.Tool {
	desc := "Run a listed check on a temporary copy of indexed files. Optional fixture is stdin and CONCLAVE_FIXTURE points to its file."
	for i, c := range t.commands {
		desc += fmt.Sprintf("\n%d: %s", i+1, c)
	}
	return llm.Tool{Name: t.Name(), Description: desc, Parameters: schema(map[string]any{
		"check_id": prop("integer", "Listed check number"), "fixture_id": prop("string", "ID returned by create_fixture"),
	}, "check_id")}
}
func (t checkTool) Run(ctx context.Context, env Env, args json.RawMessage) (result string, err error) {
	if env.Permissions.Shell == "deny" || env.Mode == domain.ModePlan {
		return "", fmt.Errorf("checks disabled by permissions or plan mode")
	}
	var in struct {
		Check   int    `json:"check_id"`
		Fixture string `json:"fixture_id"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	if in.Check < 1 || in.Check > len(t.commands) {
		return "", fmt.Errorf("unknown check_id")
	}
	t.f.mu.Lock()
	content, ok := t.f.data[in.Fixture]
	t.f.mu.Unlock()
	if in.Fixture != "" && !ok {
		return "", fmt.Errorf("unknown fixture_id for this attempt")
	}
	root, err := os.MkdirTemp("", "conclave-check-*")
	if err != nil {
		return "", err
	}
	defer func() {
		if e := os.RemoveAll(root); e != nil && err == nil {
			err = fmt.Errorf("clean check directory: %w", e)
		}
	}()
	dir := filepath.Join(root, "project")
	if err = os.Mkdir(dir, 0700); err != nil {
		return "", err
	}
	export := exec.CommandContext(ctx, "git", "checkout-index", "--all", "--prefix="+filepath.ToSlash(dir)+"/")
	export.Dir = env.Cwd
	log := proc.NewOutput(4096)
	export.Stderr = log
	if err = export.Run(); err != nil {
		return "", fmt.Errorf("export check inputs: %w: %s", err, log)
	}
	if err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if d.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("check input contains symlink: %s", d.Name())
		}
		return ctx.Err()
	}); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(ctx, verify.DefaultTimeout)
	defer cancel()
	cmd, err := proc.Command(ctx, dir, t.commands[in.Check-1])
	if err != nil {
		return "", err
	}
	cmd.Env = []string{"HOME=" + root, "USERPROFILE=" + root, "TMP=" + root, "TEMP=" + root, "TMPDIR=" + root}
	for _, k := range []string{"PATH", "SystemRoot", "COMSPEC", "PATHEXT", "LANG", "GOROOT", "GOCACHE", "GOMODCACHE"} {
		if v, ok := os.LookupEnv(k); ok {
			cmd.Env = append(cmd.Env, k+"="+v)
		}
	}
	if ok {
		path := filepath.Join(root, "input")
		if err = os.WriteFile(path, []byte(content), 0600); err != nil {
			return "", err
		}
		cmd.Env = append(cmd.Env, "CONCLAVE_FIXTURE="+path)
		cmd.Stdin = strings.NewReader(content)
	}
	out := proc.NewOutput(64000)
	cmd.Stdout, cmd.Stderr = out, out
	err = cmd.Run()
	if ctx.Err() != nil {
		return out.String(), ctx.Err()
	}
	var exit *exec.ExitError
	if err != nil && !errors.As(err, &exit) {
		return out.String(), err
	}
	return fmt.Sprintf("exit: %d\n%s", cmd.ProcessState.ExitCode(), out), nil
}
