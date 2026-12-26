package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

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
	w = httptest.NewRecorder()
	spaHandler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/workspaces/example/board", nil))
	if w.Code != http.StatusOK || w.Body.Len() == 0 {
		t.Fatalf("deep link failed: %d", w.Code)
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
