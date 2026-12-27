package web

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/texhik/conclave/internal/config"
)

type WorkspaceRecord struct {
	Path       string    `json:"path"`
	Name       string    `json:"name"`
	Slug       string    `json:"slug"`
	Key        string    `json:"key"`
	LastOpened time.Time `json:"last_opened"`
	Exists     bool      `json:"exists"`
}

type workspaceRegistry struct {
	mu    sync.Mutex
	path  string
	items map[string]WorkspaceRecord
}

func newRegistry() *workspaceRegistry {
	r := &workspaceRegistry{items: map[string]WorkspaceRecord{}}
	r.path = filepath.Join(config.GlobalDir(), "workspaces.json")
	r.load()
	return r
}

func (r *workspaceRegistry) load() {
	b, err := os.ReadFile(r.path)
	if err != nil {
		return
	}
	var list []WorkspaceRecord
	if json.Unmarshal(b, &list) == nil {
		// Reserve existing links before assigning names to older records.
		used := make(map[string]bool)
		for i, item := range list {
			if used[item.Slug] || workspaceSlug(item.Slug) != item.Slug {
				list[i].Slug = ""
			} else {
				used[item.Slug] = true
			}
		}
		for _, item := range list {
			// Prune missing entries once at startup. The hot list endpoint does
			// not stat paths, which keeps it fast on external/FUSE mounts.
			if st, err := os.Stat(item.Path); err == nil && st.IsDir() {
				if item.Slug == "" {
					item.Slug = uniqueSlug(item.Name, item.Path, used)
					used[item.Slug] = true
				}
				r.items[item.Path] = item
			}
		}
	}
}

func workspaceSlug(name string) string {
	words := strings.FieldsFunc(strings.ToLower(name), func(c rune) bool {
		return !unicode.IsLetter(c) && !unicode.IsDigit(c)
	})
	return strings.Join(words, "-")
}

func uniqueSlug(name, path string, used map[string]bool) string {
	base := workspaceSlug(name)
	if base == "" {
		base = workspaceSlug(filepath.Base(path))
	}
	if base == "" {
		base = "project"
	}
	slug := base
	for n := 2; used[slug]; n++ {
		slug = base + "-" + strconv.Itoa(n)
	}
	return slug
}

func (r *workspaceRegistry) slug(path string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.items[path].Slug
}

func (r *workspaceRegistry) register(path, name, key string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	slug := r.items[path].Slug
	if slug == "" {
		used := make(map[string]bool, len(r.items))
		for _, item := range r.items {
			used[item.Slug] = true
		}
		slug = uniqueSlug(name, path, used)
	}
	// Reopens can share a clock tick on Windows. The timestamp is both the
	// browser's millisecond sort key and the version checked by Trash.
	opened := time.Now().Truncate(time.Millisecond)
	for _, item := range r.items {
		if !opened.After(item.LastOpened) {
			opened = item.LastOpened.Truncate(time.Millisecond).Add(time.Millisecond)
		}
	}
	r.items[path] = WorkspaceRecord{
		Path: path, Name: name, Slug: slug, Key: key, LastOpened: opened,
	}
	r.saveLocked()
}

func (r *workspaceRegistry) remove(path string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.items, path)
	r.saveLocked()
}

func (r *workspaceRegistry) list() []WorkspaceRecord {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]WorkspaceRecord, 0, len(r.items))
	for _, item := range r.items {
		// Do not stat workspace paths here. They may live on slow external or
		// network mounts; opening the workspace reports missing paths.
		item.Exists = true
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastOpened.After(out[j].LastOpened) })
	return out
}

func (r *workspaceRegistry) saveLocked() {
	list := make([]WorkspaceRecord, 0, len(r.items))
	for _, item := range r.items {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].LastOpened.After(list[j].LastOpened) })
	if len(list) > 50 {
		list = list[:50]
	}
	if err := os.MkdirAll(filepath.Dir(r.path), 0o755); err != nil {
		return
	}
	b, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return
	}
	_ = os.WriteFile(r.path, b, 0o600)
}
