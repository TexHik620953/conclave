package web

import (
	"context"
	"fmt"
	"net/http"

	"github.com/texhik/conclave/internal/llm"
)

func (s *Server) openaiLoginStart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpError(w, fmt.Errorf("method not allowed"), http.StatusMethodNotAllowed)
		return
	}
	s.openaiMu.Lock()
	if s.openaiAuth != nil {
		s.openaiAuth.Close()
	}
	login, err := llm.BeginChatGPTLogin()
	if err != nil {
		s.openaiMu.Unlock()
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	s.openaiAuth = login
	s.pending = true
	s.openaiErr = ""
	authURL := login.AuthURL
	s.openaiMu.Unlock()
	_ = llm.OpenBrowser(authURL)
	go func() {
		res, err := login.Wait(context.Background())
		s.openaiMu.Lock()
		if s.openaiAuth == login {
			s.pending = false
			s.openaiAuth = nil
			if err != nil {
				s.openaiErr = err.Error()
			} else {
				s.openaiErr = ""
			}
			if res != nil && res.Email != "" {
				s.journal.record(logEntry{Area: "Settings", Message: "ChatGPT sign-in completed"})
			}
		}
		s.openaiMu.Unlock()
	}()
	writeJSON(w, http.StatusOK, map[string]any{"auth_url": authURL, "pending": true})
}

func (s *Server) openaiLoginStatus(w http.ResponseWriter, r *http.Request) {
	status := llm.CurrentChatGPTStatus()
	s.openaiMu.Lock()
	pending, errText := s.pending, s.openaiErr
	s.openaiMu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": status.Authenticated, "email": status.Email,
		"subject": status.Subject, "plan_usage": status.PlanUsage,
		"expires_at": status.ExpiresAt, "pending": pending, "error": errText,
	})
}

func (s *Server) openaiLogout(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpError(w, fmt.Errorf("method not allowed"), http.StatusMethodNotAllowed)
		return
	}
	s.openaiMu.Lock()
	if s.openaiAuth != nil {
		s.openaiAuth.Close()
		s.openaiAuth = nil
	}
	s.pending = false
	s.openaiErr = ""
	s.openaiMu.Unlock()
	if err := llm.LogoutChatGPT(r.Context()); err != nil {
		httpError(w, err, http.StatusInternalServerError)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}
