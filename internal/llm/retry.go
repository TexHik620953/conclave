package llm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

var retrySleep = func(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

var retryJitter = func() time.Duration {
	return time.Duration(time.Now().UnixNano() % int64(200*time.Millisecond))
}

func parseRetryAfter(raw string, now time.Time) time.Duration {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	if seconds, err := strconv.Atoi(raw); err == nil {
		if seconds < 0 {
			return 0
		}
		if seconds > 30 {
			seconds = 30
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(raw); err == nil {
		d := when.Sub(now)
		if d < 0 {
			return 0
		}
		if d > 30*time.Second {
			d = 30 * time.Second
		}
		return d
	}
	return 0
}

func retryDelay(attempt int, retryAfter time.Duration) time.Duration {
	if retryAfter > 0 {
		if retryAfter > 15*time.Second {
			return 15 * time.Second
		}
		return retryAfter
	}
	d := time.Duration(attempt)*500*time.Millisecond + retryJitter()
	if d > 5*time.Second {
		d = 5 * time.Second
	}
	if d < 100*time.Millisecond {
		d = 100 * time.Millisecond
	}
	return d
}

func retryAfterOf(err error) time.Duration {
	var he httpError
	if errors.As(err, &he) {
		return he.RetryAfter
	}
	var che *chatgptHTTPError
	if errors.As(err, &che) {
		return che.RetryAfter
	}
	return 0
}

// IsTransient reports transport/provider availability failures that already
// exhausted the per-request retry loop. Callers should not restart a whole
// worker repeatedly for one unavailable request.
func IsTransient(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, errProviderTimeout) {
		return true
	}
	text := strings.ToLower(err.Error())
	for _, marker := range []string{"provider timeout", "provider http 408", "provider http 409", "provider http 429", "provider http 500", "provider http 502", "provider http 503", "provider http 504"} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	if he, ok := err.(httpError); ok && retryable(he) {
		return true
	}
	if che, ok := err.(*chatgptHTTPError); ok {
		return che.Status == 408 || che.Status == 409 || che.Status == 429 || che.Status >= 500
	}
	return false
}

func retryableMessage(attempt int, err error) string {
	return fmt.Sprintf("attempt %d: %v", attempt, err)
}
