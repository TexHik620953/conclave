package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"
)

type operationResponse struct {
	status int
	header http.Header
	body   []byte
	at     time.Time
}

type operationEntry struct {
	path     string
	method   string
	done     chan struct{}
	response *operationResponse
}

func writeOperationResponse(w http.ResponseWriter, resp *operationResponse, replay bool) {
	for key, values := range resp.header {
		for _, value := range values {
			w.Header().Add(key, value)
		}
	}
	if replay {
		w.Header().Set("Idempotent-Replay", "true")
	}
	w.WriteHeader(resp.status)
	_, _ = w.Write(resp.body)
}

// idempotent caches a finished workspace command by its one-time operation_id.
// Requests without operation_id remain compatible, while clients that send it
// can safely retry after a timeout or double submit. Different commands must
// not reuse the same identifier for a workspace.
func (s *Server) idempotent(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet || r.Method == http.MethodHead || r.Method == http.MethodOptions {
			next(w, r)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if err != nil {
			httpError(w, err, http.StatusBadRequest)
			return
		}
		_ = r.Body.Close()
		r.Body = io.NopCloser(bytes.NewReader(body))
		var meta struct {
			ID          string `json:"id"`
			OperationID string `json:"operation_id"`
		}
		if len(bytes.TrimSpace(body)) > 0 {
			_ = json.Unmarshal(body, &meta)
		}
		if meta.OperationID == "" {
			meta.OperationID = strings.TrimSpace(r.URL.Query().Get("operation_id"))
		}
		if meta.ID == "" {
			meta.ID = strings.TrimSpace(r.URL.Query().Get("id"))
		}
		if meta.OperationID == "" {
			httpError(w, fmt.Errorf("operation_id is required for commands"), http.StatusBadRequest)
			return
		}
		scope := "global"
		if meta.ID != "" {
			scope = meta.ID
		}
		key := scope + "|" + meta.OperationID
		s.opsMu.Lock()
		if existing, ok := s.operations[key]; ok {
			if existing.path != r.URL.Path || existing.method != r.Method {
				s.opsMu.Unlock()
				httpError(w, fmt.Errorf("operation_id was already used for another command"), http.StatusConflict)
				return
			}
			s.opsMu.Unlock()
			select {
			case <-existing.done:
				if existing.response != nil {
					writeOperationResponse(w, existing.response, true)
					return
				}
				httpError(w, fmt.Errorf("operation result is no longer available; retry with a new operation_id"), http.StatusConflict)
			case <-r.Context().Done():
			}
			return
		}
		entry := &operationEntry{path: r.URL.Path, method: r.Method, done: make(chan struct{})}
		s.operations[key] = entry
		completed := false
		defer func() {
			if !completed {
				s.opsMu.Lock()
				delete(s.operations, key)
				s.opsMu.Unlock()
				close(entry.done)
			}
		}()
		s.pruneOperationsLocked()
		s.opsMu.Unlock()

		rec := httptest.NewRecorder()
		next(rec, r)
		response := &operationResponse{
			status: rec.Code, header: rec.Header().Clone(),
			body: append([]byte(nil), rec.Body.Bytes()...), at: time.Now(),
		}
		s.opsMu.Lock()
		entry.response = response
		completed = true
		s.opsMu.Unlock()
		close(entry.done)
		writeOperationResponse(w, response, false)
	}
}

func (s *Server) pruneOperationsLocked() {
	if len(s.operations) <= 1024 {
		return
	}
	cutoff := time.Now().Add(-time.Hour)
	for key, entry := range s.operations {
		select {
		case <-entry.done:
			if entry.response != nil && entry.response.at.Before(cutoff) {
				delete(s.operations, key)
			}
		default:
		}
	}
}
