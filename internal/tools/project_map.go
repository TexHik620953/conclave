package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/texhik/conclave/internal/llm"
)

type projectMapTool struct{}

func ProjectMapTool() Tool { return projectMapTool{} }

func (projectMapTool) Name() string { return "project_map" }
func (projectMapTool) Spec() llm.Tool {
	return llm.Tool{
		Name:        "project_map",
		Description: "Show a compact repository tree (bounded by depth and entry count). Use it before glob/list_dir to understand project layout.",
		Parameters: schema(map[string]any{
			"path":  prop("string", "Directory relative to the workspace, default ."),
			"depth": prop("integer", "Maximum directory depth (1-6, default 3)"),
			"limit": prop("integer", "Maximum entries (1-400, default 250)"),
		}),
	}
}

func (projectMapTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Path  string `json:"path"`
		Depth int    `json:"depth"`
		Limit int    `json:"limit"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	root, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	depth := in.Depth
	if depth <= 0 {
		depth = 3
	}
	if depth > 6 {
		depth = 6
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 250
	}
	if limit > 400 {
		limit = 400
	}
	base, err := filepath.Abs(env.Cwd)
	if err != nil {
		base = env.Cwd
	}
	skip := map[string]bool{
		".git": true, ".conclave": true, "node_modules": true, "vendor": true,
		"dist": true, "build": true, ".venv": true, "__pycache__": true, "target": true,
	}
	var entries []string
	truncated := false
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, relErr := filepath.Rel(base, p)
		if relErr != nil {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if rel == "." {
			return nil
		}
		if d.IsDir() && skip[d.Name()] {
			return filepath.SkipDir
		}
		if d.IsDir() && strings.Count(rel, "/") >= depth {
			return filepath.SkipDir
		}
		if d.IsDir() {
			entries = append(entries, rel+"/")
		} else {
			entries = append(entries, rel)
		}
		if len(entries) >= limit {
			truncated = true
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if len(entries) == 0 {
		return "(empty project map)", nil
	}
	sort.Strings(entries)
	out := strings.Join(entries, "\n")
	if truncated {
		out += fmt.Sprintf("\n...[project map truncated at %d entries; narrow path or depth]", limit)
	}
	return clip(out, 24_000), nil
}
