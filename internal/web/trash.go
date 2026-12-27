package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

func (s *Server) workspaceActive(ws *workspace) bool {
	ws.mu.Lock()
	starting := ws.cancel != nil
	ws.mu.Unlock()
	queue := ws.App.Queue().Status()
	return starting || ws.App.State().Busy || queue.Running || queue.Active > 0 ||
		ws.App.Conclave().Running() || len(s.liveAgents(ws)) > 0
}

func containsPath(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Only operate on the registered directory, never a path supplied in a
// deletion request. Reject redirects, missing project markers and nested
// workspaces before releasing a database handle.
func trashTarget(project, scope string, records []WorkspaceRecord) (string, error) {
	data := filepath.Join(project, ".conclave")
	target := data
	if scope == "folder" {
		target = project
	}
	if !filepath.IsAbs(project) || filepath.Clean(project) != project || filepath.Dir(project) == project {
		return "", errors.New("cannot trash a filesystem root or relative path")
	}
	real, err := filepath.EvalSymlinks(data)
	if err != nil || !samePath(real, data) {
		return "", errors.New("project data is missing or the path contains a link")
	}
	if info, err := os.Lstat(filepath.Join(data, "conclave.db")); err != nil || !info.Mode().IsRegular() {
		return "", errors.New("no local Conclave database found; use Remove from list instead")
	}
	if reason := folderProtection(target); reason != "" {
		return "", errors.New(reason)
	}
	for _, rec := range records {
		if rec.Path == project {
			continue
		}
		path := rec.Path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			path = resolved
		}
		if containsPath(target, path) || samePath(path, project) {
			return "", errors.New("another workspace uses this folder or a folder inside it")
		}
	}
	return target, nil
}

func samePath(a, b string) bool {
	rel, err := filepath.Rel(a, b)
	return err == nil && rel == "."
}

func folderProtection(target string) string {
	cwd, _ := os.Getwd()
	exe, _ := os.Executable()
	if containsPath(target, cwd) || containsPath(target, exe) {
		return "The server is running from this folder. Start it from another location to move this folder."
	}
	home, _ := os.UserHomeDir()
	for _, path := range []string{home, config.GlobalDir(), os.TempDir(), os.Getenv("SystemRoot"), os.Getenv("ProgramFiles")} {
		if path != "" && containsPath(target, path) {
			return "This folder contains a protected directory."
		}
	}
	return ""
}

func (s *Server) trashWorkspace(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ID, Scope, Confirmation string
		LastOpened              time.Time `json:"last_opened"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil || (req.Scope != "folder" && req.Scope != "data") || req.Confirmation == "" {
		httpError(w, errors.New("choose what to move and confirm the project name"), http.StatusBadRequest)
		return
	}
	records := s.registry.list()
	var project string
	for _, rec := range records {
		if workspaceID(rec.Path) == req.ID && rec.Name == req.Confirmation && rec.LastOpened.Equal(req.LastOpened) {
			project = rec.Path
			break
		}
	}
	if project == "" || s.trash == nil {
		httpError(w, errors.New("project changed or unavailable; refresh the list and confirm again"), http.StatusConflict)
		return
	}
	target, err := trashTarget(project, req.Scope, records)
	if err != nil {
		httpError(w, err, http.StatusConflict)
		return
	}
	if ws := s.get(req.ID); ws != nil {
		if ws.Path != project || s.workspaceActive(ws) {
			httpError(w, errors.New("stop agents and queue before moving this project"), http.StatusConflict)
			return
		}
		s.mu.Lock()
		delete(s.workspaces, ws.ID)
		s.mu.Unlock()
		if err := ws.App.Close(); err != nil {
			httpError(w, fmt.Errorf("cannot close project: %w", err), http.StatusConflict)
			return
		}
	}
	if err := s.trash(target); err != nil {
		httpError(w, fmt.Errorf("could not move folder to Trash: %w", err), http.StatusConflict)
		return
	}
	s.registry.remove(project)
	s.journal.record(logEntry{Area: "Workspace", Workspace: req.ID, Message: "Moved project " + req.Scope + " to Trash"})
	s.global.Publish(domain.Event{Type: "workspace.removed", WorkspaceID: req.ID})
	writeJSON(w, http.StatusOK, map[string]bool{"trashed": true})
}
