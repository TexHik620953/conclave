package web

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestServerLogsRotateRestoreAndFilter(t *testing.T) {
	testHome(t)
	s := NewServer()
	defer s.global.Close()
	s.EnableServerLogs()
	path := s.journal.path
	if err := os.Truncate(path, journalBytes); err != nil {
		t.Fatal(err)
	}
	level, message := requestFailure(errors.New("provider HTTP 429: private-response"))
	s.journal.record(logEntry{Area: "Agent", Workspace: "ws_one", Level: level, Message: message})
	s.journal.record(logEntry{Area: "Agent", Workspace: "ws_two", Level: level, Message: "Other project"})
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/state?id=private-query", nil))
	data, err := os.ReadFile(path)
	if err != nil || strings.Contains(string(data), "private") || !strings.Contains(string(data), "/api/state") {
		t.Fatalf("unexpected diagnostics: %q, %v", data, err)
	}
	if _, err := os.Stat(path + ".1"); err != nil {
		t.Fatal(err)
	}
	reopened := NewServer()
	defer reopened.global.Close()
	reopened.EnableServerLogs()
	reopened.workspaces["ws_one"] = &workspace{ID: "ws_one"}
	w = httptest.NewRecorder()
	reopened.logsHandler(w, httptest.NewRequest(http.MethodGet, "/api/logs?id=ws_one&issues=true&q=Agent", nil))
	var result struct{ Logs []logEntry }
	if err := json.Unmarshal(w.Body.Bytes(), &result); err != nil || len(result.Logs) != 1 || result.Logs[0].Message != "Request failed: provider HTTP 429" {
		t.Fatalf("restored logs: %s (%v)", w.Body, err)
	}
}
