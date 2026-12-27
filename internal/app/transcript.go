package app

import (
	"fmt"

	"github.com/texhik/conclave/internal/domain"
)

// TranscriptPage is a stable page of the active conversation transcript.
// Messages are addressed by their global 0-based index from the start of the
// conversation; appending new messages never changes older cursors.
type TranscriptPage struct {
	SessionID     string           `json:"session_id"`
	Mode          domain.Mode      `json:"mode"`
	Messages      []domain.Message `json:"messages"`
	Offset        int              `json:"offset"`
	Total         int              `json:"total"`
	HasOlder      bool             `json:"has_older"`
	NextBefore    *int             `json:"next_before,omitempty"`
	LastMessageID string           `json:"last_message_id,omitempty"`
}

const (
	defaultTranscriptLimit = 80
	maxTranscriptLimit     = 200
)

// Transcript returns one page of the active session transcript without
// embedding it in the workspace state summary. before < 0 requests the newest
// page; a non-negative before is the exclusive end cursor for an older page.
func (a *App) Transcript(sessionID, mode string, before, limit int) (TranscriptPage, error) {
	a.mu.Lock()
	sess := cloneSession(a.session)
	concl := a.concl
	a.mu.Unlock()
	if sess == nil {
		return TranscriptPage{}, fmt.Errorf("no active conversation")
	}
	if sessionID != "" && sessionID != sess.ID {
		return TranscriptPage{}, fmt.Errorf("session changed; refresh the conversation")
	}
	if mode != "" && domain.Mode(mode) != sess.Mode {
		return TranscriptPage{}, fmt.Errorf("conversation mode changed; refresh the conversation")
	}
	var messages []domain.Message
	if sess.Mode == domain.ModeConclave {
		if concl != nil {
			messages = concl.Messages()
		} else {
			messages = sess.ConclaveMessages
		}
	} else {
		messages = sess.Messages
	}
	if limit <= 0 {
		limit = defaultTranscriptLimit
	}
	if limit > maxTranscriptLimit {
		limit = maxTranscriptLimit
	}
	total := len(messages)
	end := total
	if before >= 0 {
		if before > total {
			before = total
		}
		end = before
	}
	start := end - limit
	if start < 0 {
		start = 0
	}
	page := TranscriptPage{
		SessionID: sess.ID, Mode: sess.Mode,
		Messages: append([]domain.Message(nil), messages[start:end]...),
		Offset:   start, Total: total, HasOlder: start > 0,
	}
	if page.HasOlder {
		next := start
		page.NextBefore = &next
	}
	if total > 0 {
		page.LastMessageID = messages[total-1].ID
	}
	if page.Messages == nil {
		page.Messages = []domain.Message{}
	}
	return page, nil
}
