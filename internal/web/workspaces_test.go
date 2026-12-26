package web

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestWorkspaceCreateAndReopen(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", root)
	t.Setenv("HOME", root)
	t.Setenv("USERPROFILE", root)
	s := NewServer()
	defer func() {
		for _, ws := range s.workspaces {
			_ = ws.App.Close()
		}
		s.global.Close()
	}()
	open := func(path string, create bool, status int) {
		t.Helper()
		body, _ := json.Marshal(map[string]any{"path": path, "create": create, "new_only": true})
		w := httptest.NewRecorder()
		s.openWorkspace(w, httptest.NewRequest(http.MethodPost, "/api/workspace/open", bytes.NewReader(body)))
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	path := filepath.Join(root, "first")
	open("~/first", false, http.StatusBadRequest)
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("opening a missing path created a folder")
	}
	open("~/first", true, http.StatusOK)
	open("~/first", true, http.StatusBadRequest)
	slug := s.registry.slug(path)
	open("~/second", true, http.StatusOK)
	open(path, false, http.StatusOK)
	items := s.registry.list()
	if len(items) != 2 || items[0].Path != path || items[0].Slug != slug || slug == "" {
		t.Fatalf("reopening must update recency and preserve the slug: %+v", items)
	}
}

func TestWorkspaceLinkAfterRestart(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	path := t.TempDir()
	newRegistry().register(path, "example", "EX")

	s := NewServer()
	w := httptest.NewRecorder()
	s.workspacesList(w, httptest.NewRequest(http.MethodGet, "/api/workspaces", nil))
	var data struct {
		Workspaces []struct{ ID, Slug string }
	}
	if err := json.Unmarshal(w.Body.Bytes(), &data); err != nil {
		t.Fatal(err)
	}
	if len(data.Workspaces) != 1 || data.Workspaces[0].ID != workspaceID(path) || data.Workspaces[0].Slug != "example" {
		t.Fatalf("unexpected registry: %s", w.Body)
	}

	id := data.Workspaces[0].ID
	for _, path := range []string{"board", "board/TEST-1", "questions/q_1", "team/ses_1", "conclave/ses_1", "settings/profiles"} {
		w = httptest.NewRecorder()
		spaHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workspaces/example/"+path, nil))
		if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte(`id="app"`)) {
			t.Fatalf("deep link %s failed: %d", path, w.Code)
		}
	}
	w = httptest.NewRecorder()
	s.deleteWorkspace(w, httptest.NewRequest(http.MethodDelete, "/api/workspace?id="+id, nil))
	if w.Code != http.StatusOK || len(newRegistry().list()) != 0 {
		t.Fatal("inactive workspace was not forgotten by ID")
	}
}

func TestWorkspaceSlugCollisions(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a, b := t.TempDir(), t.TempDir()
	r := newRegistry()
	r.register(a, "Мой проект", "A")
	r.register(b, "Мой / проект!", "B")
	r.register(a, "Мой проект", "A")
	if r.slug(a) != "мой-проект" || r.slug(b) != "мой-проект-2" {
		t.Fatal(r.list())
	}
	r.remove(a)
	if newRegistry().slug(b) != "мой-проект-2" {
		t.Fatal("removing a duplicate changed the remaining link")
	}
	if uniqueSlug("", "studio", nil) != "studio" {
		t.Fatal("missing folder name fallback")
	}
}
