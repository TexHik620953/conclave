package conclave

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/texhik/conclave/internal/domain"
)

func coarseRetryReason(err error) string {
	if err == nil {
		return ""
	}
	text := strings.ToLower(err.Error())
	switch {
	case errors.Is(err, context.Canceled):
		return "cancelled"
	case strings.Contains(text, "output limit"):
		return "output_limit"
	case strings.Contains(text, "verification failed"):
		return "verification_failed"
	case strings.Contains(text, "context window"):
		return "context_limit"
	case strings.Contains(text, "timeout") || strings.Contains(text, "timed out"):
		return "timeout"
	case strings.Contains(text, "write_scope"):
		return "write_scope"
	default:
		return "attempt_failed"
	}
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func (s *Service) recordInterval(runID, name, reason, outcome string, start, end time.Time) {
	if s.usage == nil || start.IsZero() || !end.After(start) {
		return
	}
	_ = s.usage.AddSpan(context.Background(), domain.MetricSpan{
		Kind: "interval", Name: name, RunID: runID, SessionID: s.sessionID, Reason: reason, Outcome: outcome,
		StartedAt: start, EndedAt: end, DurationMS: end.Sub(start).Milliseconds(),
	})
}
