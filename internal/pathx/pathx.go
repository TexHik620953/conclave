// Package pathx contains path normalization and containment helpers shared by
// project binding and worktree/checkpoint validation.
package pathx

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Clean returns an absolute, clean path when possible.
func Clean(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	return filepath.Clean(p)
}

// IsAbs reports whether p is an absolute path.
func IsAbs(p string) bool {
	return filepath.IsAbs(strings.TrimSpace(p))
}

// Key returns a comparison key for a path. Windows paths are case-insensitive.
func Key(p string) string {
	p = Clean(p)
	if runtime.GOOS == "windows" {
		p = strings.ToLower(p)
	}
	return p
}

// Same reports whether two paths point to the same location.
func Same(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	return Key(resolve(a)) == Key(resolve(b))
}

// Within reports whether target is the same as root or lives inside it. Paths
// are compared after resolving symlinks when the target exists, so a link
// cannot escape a workspace boundary.
func Within(root, target string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(target) == "" {
		return false
	}
	r := resolve(root)
	t := resolve(target)
	if runtime.GOOS == "windows" {
		r = strings.ToLower(r)
		t = strings.ToLower(t)
	}
	rel, err := filepath.Rel(r, t)
	if err != nil || filepath.IsAbs(rel) {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)))
}

func resolve(p string) string {
	c := Clean(p)
	if c == "" {
		return ""
	}
	if evaluated, err := filepath.EvalSymlinks(c); err == nil {
		return filepath.Clean(evaluated)
	}
	// The path may not exist yet (for example a stale worktree). Resolve the
	// closest existing ancestor so symlinked parents are still handled.
	current := c
	var suffix []string
	for {
		parent := filepath.Dir(current)
		if parent == current {
			return c
		}
		suffix = append([]string{filepath.Base(current)}, suffix...)
		current = parent
		if evaluated, err := filepath.EvalSymlinks(current); err == nil {
			parts := append([]string{evaluated}, suffix...)
			return filepath.Clean(filepath.Join(parts...))
		}
	}
}

// CommonPath returns the longest shared parent directory of two paths, or ""
// when they share no meaningful root.
func CommonPath(a, b string) string {
	a, b = Clean(a), Clean(b)
	if a == "" || b == "" {
		return ""
	}
	for {
		if Within(a, b) {
			return a
		}
		parent := filepath.Dir(a)
		if parent == a {
			return ""
		}
		a = parent
	}
}
