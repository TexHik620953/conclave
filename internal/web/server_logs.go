package web

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/texhik/conclave/internal/config"
	"github.com/texhik/conclave/internal/domain"
)

const (
	journalBytes = 1 << 20
	recentLimit  = 500
)

// Messages are fixed descriptions. Never persist raw event text, provider
// responses, request parameters, credentials, local paths or tool output.
type logEntry struct {
	Time       time.Time `json:"time"`
	Level      string    `json:"level"`
	Area       string    `json:"area"`
	Message    string    `json:"message"`
	Workspace  string    `json:"workspace,omitempty"`
	Session    string    `json:"session,omitempty"`
	Run        string    `json:"run,omitempty"`
	Task       string    `json:"task,omitempty"`
	DurationMS int64     `json:"duration_ms,omitempty"`
}

type serverJournal struct {
	mu      sync.Mutex
	path    string
	entries []logEntry
}

// EnableServerLogs is called once before serving. Embedded servers can keep
// diagnostics in memory without touching the user's configuration directory.
func (s *Server) EnableServerLogs() {
	j := &s.journal
	j.path = filepath.Join(config.GlobalDir(), "server.jsonl")
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		j.memoryOnly(err)
	} else {
		j.restore(j.path + ".1")
		j.restore(j.path)
	}
	j.record(logEntry{Area: "Server", Message: "Server started"})
}

func (j *serverJournal) restore(path string) {
	f, err := os.Open(path)
	if err != nil {
		if !os.IsNotExist(err) {
			log.Printf("Cannot read server diagnostics: %v", err)
		}
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(io.LimitReader(f, journalBytes))
	for scanner.Scan() {
		var entry logEntry
		if json.Unmarshal(scanner.Bytes(), &entry) == nil && !entry.Time.IsZero() {
			j.remember(entry)
		}
	}
}

func (j *serverJournal) remember(entry logEntry) {
	j.entries = append(j.entries, entry)
	if len(j.entries) > recentLimit {
		j.entries = j.entries[1:]
	}
}

func (j *serverJournal) memoryOnly(err error) {
	log.Printf("Server diagnostics switched to memory only: %v", err)
	j.path = ""
}

func (j *serverJournal) record(entry logEntry) {
	j.mu.Lock()
	defer j.mu.Unlock()
	entry.Time = time.Now().UTC()
	if entry.Level == "" {
		entry.Level = "info"
	}
	j.remember(entry)
	if j.path == "" {
		return
	}
	if entry.Level != "info" {
		log.Printf("%s: %s (%s)", entry.Area, entry.Message, entry.Workspace)
	}
	data, err := json.Marshal(entry)
	if err != nil {
		return
	}
	if st, err := os.Stat(j.path); err == nil && st.Size()+int64(len(data))+1 > journalBytes {
		if err := os.Rename(j.path, j.path+".1"); err != nil {
			j.memoryOnly(err)
			return
		}
	}
	f, err := os.OpenFile(j.path, os.O_APPEND|os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		j.memoryOnly(err)
		return
	}
	_, err = f.Write(append(data, '\n'))
	if err = errors.Join(err, f.Close()); err != nil {
		j.memoryOnly(err)
	}
}

var providerStatus = regexp.MustCompile(`provider HTTP [1-5]\d\d\b`)

func requestFailure(err error) (string, string) {
	var netErr net.Error
	switch {
	case errors.Is(err, context.Canceled):
		return "info", "Request cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "error", "Request timed out"
	case netErr != nil:
		return "error", "Network request failed"
	}
	if reason := providerStatus.FindString(err.Error()); reason != "" {
		return "error", "Request failed: " + reason
	}
	return "error", "Request failed"
}

func (j *serverJournal) event(ev domain.Event) {
	entry := logEntry{Area: "Team", Workspace: ev.WorkspaceID, Session: ev.SessionID, Run: ev.RunID, Task: ev.TaskID}
	switch ev.Type {
	case "run.phase_changed":
		payload, _ := ev.Payload.(map[string]any)
		phase, _ := payload["phase"].(domain.RunPhase)
		switch phase {
		case domain.RunFailed:
			entry.Level = "error"
		case domain.RunPaused:
			entry.Level = "warning"
		case domain.RunApproval, domain.RunReviewing, domain.RunRunning, domain.RunCompleted, domain.RunCancelled, domain.RunPlanning:
		default:
			return
		}
		entry.Message = "Run " + strings.ReplaceAll(string(phase), "_", " ")
	case "queue.error":
		entry.Level, entry.Area, entry.Message = "error", "Board", "Queue error"
	case "merge.conflict":
		entry.Level, entry.Message = "error", "Merge conflict"
	case "task.finished":
		entry.Area, entry.Message = "Board", "Task attempt finished"
		payload, _ := ev.Payload.(map[string]any)
		switch payload["outcome"] {
		case "review":
			entry.Message = "Task ready for review"
		case "cancelled":
			entry.Message = "Task attempt cancelled"
		case "failed":
			entry.Level, entry.Message = "warning", "Task attempt failed"
		}
	case "tool.failed":
		entry.Level, entry.Area, entry.Message = "warning", "Agent", "Tool call failed"
	default:
		return
	}
	j.record(entry)
}

type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}

func (j *serverJournal) observeAPI(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.URL.Path == "/api/logs" {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		out := &statusWriter{ResponseWriter: w}
		next.ServeHTTP(out, r)
		if out.status < 400 || !strings.HasPrefix(r.Pattern, "/api/") {
			return
		}
		level := "warning"
		if out.status >= 500 {
			level = "error"
		}
		j.record(logEntry{Level: level, Area: "API", Message: r.Pattern + " · HTTP " + strconv.Itoa(out.status), DurationMS: time.Since(start).Milliseconds()})
	})
}

func (s *Server) logsHandler(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	id := q.Get("id")
	if id != "" && s.get(id) == nil {
		httpError(w, errors.New("workspace not found"), http.StatusNotFound)
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	if limit < 1 {
		limit = 50
	}
	filter := strings.ToLower(strings.TrimSpace(q.Get("q")))
	issues := q.Get("issues") == "true"
	out := make([]logEntry, 0, min(limit, recentLimit))
	j := &s.journal
	j.mu.Lock()
	persistent := j.path != ""
	total := 0
	for i := len(j.entries) - 1; i >= 0; i-- {
		entry := j.entries[i]
		if entry.Workspace != "" && entry.Workspace != id || issues && entry.Level == "info" {
			continue
		}
		if filter != "" && !strings.Contains(strings.ToLower(strings.Join([]string{entry.Area, entry.Message, entry.Level, entry.Task, entry.Session, entry.Run}, " ")), filter) {
			continue
		}
		total++
		if len(out) < limit {
			out = append(out, entry)
		}
	}
	j.mu.Unlock()
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"logs": out, "total": total, "persistent": persistent})
}
