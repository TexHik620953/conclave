package tools

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/llm"
)

func schema(props map[string]any, required ...string) map[string]any {
	return map[string]any{
		"type": "object", "properties": props, "required": required,
		"additionalProperties": false,
	}
}

func prop(t, desc string) map[string]any {
	return map[string]any{"type": t, "description": desc}
}

type readFile struct{}

func (readFile) Name() string { return "read_file" }
func (readFile) Spec() llm.Tool {
	return llm.Tool{Name: "read_file", Description: "Read a text file. Each line starts with a line number and tab that are not part of the file. Prefer targeted ranges for large files.",
		Parameters: schema(map[string]any{
			"path":   prop("string", "File path, relative to the workspace"),
			"offset": prop("integer", "1-based line to start from"),
			"limit":  prop("integer", "Maximum number of lines"),
		}, "path")}
}
func (readFile) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Path   string `json:"path"`
		Offset int    `json:"offset"`
		Limit  int    `json:"limit"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	p, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	text := string(b)
	if !utf8ish(text) {
		return "", fmt.Errorf("file %s looks binary", in.Path)
	}
	version := fileVersion(text)
	lines := strings.Split(text, "\n")
	start := in.Offset
	if start < 1 {
		start = 1
	}
	if start > len(lines) {
		return fmt.Sprintf("version: %s\n", version), nil
	}
	limit := in.Limit
	if limit <= 0 || limit > 400 {
		limit = 300
	}
	end := start - 1 + limit
	if end > len(lines) {
		end = len(lines)
	}
	var bld strings.Builder
	for i := start - 1; i < end; i++ {
		fmt.Fprintf(&bld, "%6d\t%s\n", i+1, lines[i])
	}
	if end < len(lines) {
		fmt.Fprintf(&bld, "\n...[lines %d-%d of %d; use offset=%d to continue]", start, end, len(lines), end+1)
	}
	return fmt.Sprintf("version: %s\n%s", version, clip(bld.String(), 48_000)), nil
}

func utf8ish(s string) bool {
	return !strings.ContainsRune(s, 0)
}

type writeFile struct{}

func (writeFile) Name() string { return "write_file" }
func (writeFile) Spec() llm.Tool {
	return llm.Tool{Name: "write_file", Description: "Create or completely replace a text file.",
		Parameters: schema(map[string]any{
			"path":    prop("string", "File path, relative to the workspace"),
			"content": prop("string", "Full file content"),
		}, "path", "content")}
}
func (writeFile) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	if err := bound(env); err != nil {
		return "", err
	}
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	p, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	if err := checkWriteScope(env, p); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return "", err
	}
	if err := os.WriteFile(p, []byte(in.Content), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("wrote %d bytes to %s", len(in.Content), in.Path), nil
}

type editFile struct{}

// EditMismatchError reports an exact-edit failure with the current file
// version and a small, safe diagnostic hint. It never fuzzy-writes the file.
type EditMismatchError struct {
	Path    string
	Version string
	Line    int
	Message string
}

func (e *EditMismatchError) Error() string { return e.Message }

func fileVersion(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:4])
}

func editMismatchError(path, content, old, prefix string) *EditMismatchError {
	version := fileVersion(content)
	lines := strings.Split(content, "\n")
	hintLine := 0
	for _, raw := range strings.Split(old, "\n") {
		needle := strings.TrimSpace(raw)
		if len(needle) < 3 {
			continue
		}
		if len(needle) > 80 {
			needle = needle[:80]
		}
		if idx := strings.Index(content, needle); idx >= 0 {
			hintLine = strings.Count(content[:idx], "\n") + 1
			break
		}
		if idx := strings.Index(strings.ToLower(content), strings.ToLower(needle)); idx >= 0 {
			hintLine = strings.Count(content[:idx], "\n") + 1
			break
		}
	}
	hint := "no similar text found; call read_file to inspect the current file content"
	if hintLine > 0 {
		start := hintLine - 3
		if start < 1 {
			start = 1
		}
		end := hintLine + 3
		if end > len(lines) {
			end = len(lines)
		}
		var b strings.Builder
		fmt.Fprintf(&b, "near line %d (read_file offset=%d):", hintLine, start)
		for i := start - 1; i < end; i++ {
			line := lines[i]
			if len(line) > 120 {
				line = line[:120] + "..."
			}
			fmt.Fprintf(&b, "\n%5d\t%s", i+1, line)
		}
		hint = b.String()
	}
	if prefix == "" {
		prefix = "old_string not found"
	}
	msg := fmt.Sprintf("%s in %s (version %s). %s. Exact editing only: do not guess or fuzzy-write; use read_file for the hinted range or write_file to replace the whole file.", prefix, path, version, hint)
	return &EditMismatchError{Path: path, Version: version, Line: hintLine, Message: msg}
}

func (editFile) Name() string { return "edit_file" }
func (editFile) Spec() llm.Tool {
	return llm.Tool{Name: "edit_file", Description: "Replace an exact text block in a file. old_string must occur exactly once unless replace_all is true. Optional version must match the current file version.",
		Parameters: schema(map[string]any{
			"path":        prop("string", "File path, relative to the workspace"),
			"old_string":  prop("string", "Exact text to replace"),
			"new_string":  prop("string", "Replacement text"),
			"replace_all": prop("boolean", "Replace every occurrence"),
			"version":     prop("string", "Optional version returned by read_file or edit_file"),
		}, "path", "old_string", "new_string")}
}
func (editFile) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	if err := bound(env); err != nil {
		return "", err
	}
	var in struct {
		Path       string `json:"path"`
		Old        string `json:"old_string"`
		New        string `json:"new_string"`
		ReplaceAll bool   `json:"replace_all"`
		Version    string `json:"version"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	if in.Old == "" {
		return "", errors.New("old_string is empty")
	}
	p, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	if err := checkWriteScope(env, p); err != nil {
		return "", err
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	s := string(b)
	version := fileVersion(s)
	if strings.TrimSpace(in.Version) != "" && strings.TrimSpace(in.Version) != version {
		return "", editMismatchError(in.Path, s, in.Old, fmt.Sprintf("file version mismatch: expected %s, current", strings.TrimSpace(in.Version)))
	}
	count := strings.Count(s, in.Old)
	if count == 0 {
		return "", editMismatchError(in.Path, s, in.Old, "")
	}
	if count > 1 && !in.ReplaceAll {
		return "", editMismatchError(in.Path, s, in.Old, fmt.Sprintf("old_string occurs %d times; provide more context or set replace_all", count))
	}
	next := strings.ReplaceAll(s, in.Old, in.New)
	if err := os.WriteFile(p, []byte(next), 0o644); err != nil {
		return "", err
	}
	return fmt.Sprintf("edited %s (%d replacement(s), version %s)", in.Path, count, fileVersion(next)), nil
}

type listDir struct{}

func (listDir) Name() string { return "list_dir" }
func (listDir) Spec() llm.Tool {
	return llm.Tool{Name: "list_dir", Description: "List files and directories.",
		Parameters: schema(map[string]any{"path": prop("string", "Directory path")}, "path")}
}
func (listDir) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Path string `json:"path"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	p, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	entries, err := os.ReadDir(p)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range entries {
		if e.IsDir() {
			fmt.Fprintf(&b, "%s/\n", e.Name())
		} else {
			info, _ := e.Info()
			if info != nil {
				fmt.Fprintf(&b, "%s\t%d\n", e.Name(), info.Size())
			} else {
				fmt.Fprintln(&b, e.Name())
			}
		}
	}
	return clip(b.String(), 40_000), nil
}

type globTool struct{}

func (globTool) Name() string { return "glob" }
func (globTool) Spec() llm.Tool {
	return llm.Tool{Name: "glob", Description: "Find files by glob pattern. Supports **.",
		Parameters: schema(map[string]any{
			"pattern": prop("string", "Glob pattern, e.g. **/*.go"),
			"path":    prop("string", "Directory to search from"),
		}, "pattern")}
}
func (globTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	root, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	re, err := globRegexp(in.Pattern)
	if err != nil {
		return "", err
	}
	var out []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == ".conclave") {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		if !d.IsDir() && re.MatchString(filepath.ToSlash(rel)) {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	sort.Strings(out)
	if len(out) > 500 {
		out = out[:500]
	}
	return strings.Join(out, "\n"), nil
}

func globRegexp(pattern string) (*regexp.Regexp, error) {
	var b strings.Builder
	b.WriteString("^")
	pattern = filepath.ToSlash(pattern)
	for i := 0; i < len(pattern); i++ {
		switch pattern[i] {
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				b.WriteString(".*")
				i++
				if i+1 < len(pattern) && pattern[i+1] == '/' {
					i++
				}
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(pattern[i])))
		}
	}
	b.WriteString("$")
	return regexp.Compile(b.String())
}

type grepTool struct{}

func (grepTool) Name() string { return "grep" }
func (grepTool) Spec() llm.Tool {
	return llm.Tool{Name: "grep", Description: "Search file contents with a regular expression.",
		Parameters: schema(map[string]any{
			"pattern": prop("string", "Regular expression"),
			"path":    prop("string", "File or directory to search"),
			"include": prop("string", "Optional glob, e.g. *.go"),
		}, "pattern")}
}
func (grepTool) Run(ctx context.Context, env Env, args json.RawMessage) (string, error) {
	var in struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
		Include string `json:"include"`
	}
	if err := input(args, &in); err != nil {
		return "", err
	}
	root, err := safePath(env.Cwd, in.Path, env.Permissions)
	if err != nil {
		return "", err
	}
	re, err := regexp.Compile(in.Pattern)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	matches := 0
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || ctx.Err() != nil {
			return nil
		}
		if d.IsDir() && (d.Name() == ".git" || d.Name() == "node_modules" || d.Name() == ".conclave") {
			return filepath.SkipDir
		}
		if d.IsDir() {
			return nil
		}
		if in.Include != "" {
			if ok, _ := filepath.Match(in.Include, d.Name()); !ok {
				return nil
			}
		}
		if info, err := d.Info(); err != nil || info.Size() > 2_000_000 {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil || !utf8ish(string(data)) {
			return nil
		}
		rel, _ := filepath.Rel(env.Cwd, p)
		for i, line := range strings.Split(string(data), "\n") {
			if re.MatchString(line) {
				fmt.Fprintf(&b, "%s:%d:%s\n", filepath.ToSlash(rel), i+1, clip(line, 300))
				matches++
				if matches >= 200 {
					return filepath.SkipAll
				}
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if b.Len() == 0 {
		return "no matches", nil
	}
	return clip(b.String(), 32_000), nil
}

var _ = bytes.MinRead
var _ = config.Permissions{}
