package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
	"github.com/texhik/conclave/internal/llm"
)

type Env struct {
	Cwd         string
	Mode        domain.Mode
	Permissions config.Permissions
	WriteScope  []string
	ReadOnly    bool
	RunID       string
	TaskID      string
	AgentID     string
	SessionID   string
	Extra       map[string]any
}

// ScopeError reports an attempted write that the task's role or write_scope
// forbids. Agents treat repeated scope errors as a stuck loop and stop early.
type ScopeError struct {
	Message string
}

func (e *ScopeError) Error() string { return e.Message }

func (e Env) ExtraString(key string) string {
	if e.Extra == nil {
		return ""
	}
	if v, ok := e.Extra[key].(string); ok {
		return v
	}
	return ""
}

type Tool interface {
	Name() string
	Spec() llm.Tool
	Run(ctx context.Context, env Env, args json.RawMessage) (string, error)
}

type Registry struct {
	tools map[string]Tool
	order []string
}

func NewRegistry() *Registry {
	return &Registry{tools: map[string]Tool{}}
}

func (r *Registry) Add(t Tool) {
	if _, ok := r.tools[t.Name()]; !ok {
		r.order = append(r.order, t.Name())
	}
	r.tools[t.Name()] = t
}

func (r *Registry) Get(name string) (Tool, bool) {
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) Specs() []llm.Tool {
	out := make([]llm.Tool, 0, len(r.order))
	for _, name := range r.order {
		if t, ok := r.tools[name]; ok {
			out = append(out, t.Spec())
		}
	}
	return out
}

func (r *Registry) Names() []string {
	return append([]string(nil), r.order...)
}

func (r *Registry) Clone() *Registry {
	n := NewRegistry()
	for _, name := range r.order {
		n.Add(r.tools[name])
	}
	return n
}

func (r *Registry) Only(names ...string) *Registry {
	if len(names) == 0 {
		return r.Clone()
	}
	allowed := map[string]bool{}
	for _, n := range names {
		allowed[n] = true
	}
	n := NewRegistry()
	for _, name := range r.order {
		if allowed[name] {
			n.Add(r.tools[name])
		}
	}
	return n
}

func (r *Registry) Without(names ...string) *Registry {
	denied := map[string]bool{}
	for _, n := range names {
		denied[n] = true
	}
	n := NewRegistry()
	for _, name := range r.order {
		if !denied[name] {
			n.Add(r.tools[name])
		}
	}
	return n
}

func Builtins() *Registry {
	r := NewRegistry()
	r.Add(readFile{})
	r.Add(writeFile{})
	r.Add(editFile{})
	r.Add(listDir{})
	r.Add(globTool{})
	r.Add(grepTool{})
	r.Add(readSymbolTool{})
	r.Add(goCheckTool{})
	r.Add(shellTool{})
	r.Add(gitTool{})
	r.Add(projectMapTool{})
	r.Add(webFetch{})
	return r
}

func ReadOnly() *Registry {
	return Builtins().Only("read_file", "read_symbol", "list_dir", "glob", "grep", "git", "project_map", "web_fetch")
}

func safePath(cwd, p string, perms config.Permissions) (string, error) {
	if p == "" {
		p = "."
	}
	if !filepath.IsAbs(p) {
		p = filepath.Join(cwd, p)
	}
	p = filepath.Clean(p)
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	if perms.OutsideCwd == "allow" {
		return p, nil
	}
	root := cwd
	if abs, err := filepath.Abs(cwd); err == nil {
		root = abs
	}
	rel, err := filepath.Rel(root, p)
	if err != nil || outsideRel(rel) {
		return "", fmt.Errorf("path %q is outside workspace", p)
	}
	return p, nil
}

func outsideRel(rel string) bool {
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "..") {
		return true
	}
	return runtime.GOOS == "windows" && strings.HasPrefix(strings.ToLower(rel), "..")
}

func checkWriteScope(env Env, absPath string) error {
	if len(env.WriteScope) == 0 {
		return nil
	}
	root, err := filepath.Abs(env.Cwd)
	if err != nil {
		root = env.Cwd
	}
	rel, err := filepath.Rel(root, absPath)
	if err != nil || outsideRel(rel) {
		return &ScopeError{Message: fmt.Sprintf("path %s is outside this task's write_scope", absPath)}
	}
	rel = filepath.ToSlash(rel)
	for _, raw := range env.WriteScope {
		scope := strings.TrimSpace(filepath.ToSlash(raw))
		if scope == "" {
			continue
		}
		if filepath.IsAbs(raw) {
			if relScope, err := filepath.Rel(root, raw); err == nil {
				scope = filepath.ToSlash(relScope)
			}
		}
		scope = strings.TrimPrefix(scope, "./")
		scope = strings.TrimSuffix(scope, "/")
		if strings.ContainsAny(scope, "*?[") {
			if ok, _ := filepath.Match(scope, rel); ok {
				return nil
			}
			if ok, _ := filepath.Match(scope+"/*", rel); ok {
				return nil
			}
			continue
		}
		if rel == scope || strings.HasPrefix(rel, scope+"/") {
			return nil
		}
	}
	return &ScopeError{Message: fmt.Sprintf("path %s is outside this task's write_scope (%s); do not retry this path or bypass it with shell. Modify only allowed paths or report a blocker instead", rel, strings.Join(env.WriteScope, ", "))}
}

func bound(env Env) error {
	if env.Mode == domain.ModePlan {
		return errors.New("write operations are disabled in plan mode")
	}
	if env.Permissions.Write == "deny" {
		return errors.New("write operations are disabled by permissions")
	}
	return nil
}

func input(args json.RawMessage, v any) error {
	if len(args) == 0 {
		return nil
	}
	return json.Unmarshal(args, v)
}

func clip(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + fmt.Sprintf("\n...[truncated %d bytes]", len(s)-max)
}

func readText(path string, max int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	_ = max
	return string(b), nil
}
