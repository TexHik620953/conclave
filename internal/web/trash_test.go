package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/texhik/conclave/internal/domain"
)

func TestWorkspaceTrash(t *testing.T) {
	// Use a real directory, even when the runner's temp path is an 8.3 alias.
	root, err := filepath.EvalSymlinks(testHome(t))
	if err != nil {
		t.Fatal(err)
	}
	s := NewServer()
	defer closeTestServer(s)
	h := s.Handler()
	for _, scope := range []string{"data", "folder"} {
		path := filepath.Join(root, "Demo "+scope)
		if err := os.Mkdir(path, 0700); err != nil {
			t.Fatal(err)
		}
		ws, _ := openTestProject(t, s, path)
		rec := s.registry.list()[0]
		req := map[string]any{"id": ws.ID, "scope": scope, "confirmation": rec.Name, "last_opened": rec.LastOpened}
		post := func(status int) {
			t.Helper()
			req["operation_id"] = domain.NewID("op")
			body, _ := json.Marshal(req)
			w := httptest.NewRecorder()
			h.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/workspace/trash", bytes.NewReader(body)))
			if w.Code != status {
				t.Fatalf("%s: %d %s", scope, w.Code, w.Body)
			}
		}
		s.trash = func(string) error { t.Fatal("unsafe request reached trash"); return nil }
		req["confirmation"] = "wrong"
		post(409)
		req["confirmation"] = rec.Name
		ws.cancel = context.CancelFunc(func() {})
		post(409)
		ws.cancel = nil
		openTestProject(t, s, path)
		post(409)
		req["last_opened"] = s.registry.list()[0].LastOpened
		target := path
		if scope == "data" {
			target = filepath.Join(path, ".conclave")
		}
		s.trash = func(string) error { return errors.New("unavailable") }
		post(409)
		if len(s.registry.list()) != 1 {
			t.Fatal("lost workspace on failed trash")
		}
		openTestProject(t, s, path)
		req["last_opened"] = s.registry.list()[0].LastOpened
		s.trash = func(p string) error {
			if p != target {
				t.Fatalf("unexpected target %s", p)
			}
			if os.Getenv("CONCLAVE_TEST_OS_TRASH") == "1" {
				return moveToTrash(p)
			}
			return os.Rename(p, filepath.Join(root, "trash-"+scope))
		}
		post(200)
		if _, err := os.Stat(target); !os.IsNotExist(err) || len(s.registry.list()) != 0 || s.get(ws.ID) != nil {
			t.Fatal("workspace still present")
		}
		if _, err := os.Stat(path); scope == "data" && err != nil {
			t.Fatal(err)
		}
	}
}
