package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// StatusError is a non-2xx response from the provider.
type StatusError struct {
	StatusCode int
	Type       string
	Code       string
	Message    string
	RetryAfter time.Duration
}

func (e *StatusError) Error() string {
	s := "API error"
	if e.StatusCode != 0 {
		s = fmt.Sprintf("API error %d", e.StatusCode)
	}
	s += ": " + e.Message
	if e.Code != "" {
		s += " (" + e.Code + ")"
	}
	switch e.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		s += "\nCheck api_key for this provider in ashron.yaml."
	case http.StatusNotFound:
		s += "\nCheck base_url and the model name in ashron.yaml."
	}
	return s
}

// IsContextLengthExceeded reports whether the request was rejected because the
// conversation does not fit into the model's context window.
func IsContextLengthExceeded(err error) bool {
	var se *StatusError
	if !errors.As(err, &se) {
		return false
	}
	text := strings.ToLower(se.Code + " " + se.Type + " " + se.Message)
	for _, marker := range []string{
		"context_length_exceeded", "maximum context length", "context window",
		"context length", "prompt is too long", "exceed_context_size", "exceeds the available context",
	} {
		if strings.Contains(text, marker) {
			return true
		}
	}
	return false
}

// IsRetryable reports whether repeating the same request may succeed.
func IsRetryable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) {
		return false
	}
	var se *StatusError
	if errors.As(err, &se) {
		if se.Code == "insufficient_quota" || se.Type == "insufficient_quota" || IsContextLengthExceeded(err) {
			return false
		}
		switch se.StatusCode {
		case http.StatusRequestTimeout, http.StatusConflict, http.StatusTooManyRequests:
			return true
		case 0:
			// Reported inside a stream, without an HTTP status.
			text := strings.ToLower(se.Code + " " + se.Type)
			return strings.Contains(text, "server") || strings.Contains(text, "rate_limit") || strings.Contains(text, "overloaded")
		}
		return se.StatusCode >= 500
	}
	var pe *protocolError
	return !errors.As(err, &pe)
}

// protocolError is a malformed response; retrying will not help.
type protocolError struct{ err error }

func (e *protocolError) Error() string { return e.err.Error() }
func (e *protocolError) Unwrap() error { return e.err }

const (
	maxRequestAttempts = 5
	maxRetryDelay      = 60 * time.Second
)

// retryDelay returns how long to wait before attempt+1 (attempt starts at 1).
func (c *Client) retryDelay(attempt int, err error) time.Duration {
	var se *StatusError
	if errors.As(err, &se) && se.RetryAfter > 0 {
		return min(se.RetryAfter, maxRetryDelay)
	}
	return min(c.retryBase<<(attempt-1), maxRetryDelay)
}

func parseRetryAfter(h string) time.Duration {
	if secs, err := strconv.ParseFloat(strings.TrimSpace(h), 64); err == nil && secs > 0 {
		return time.Duration(secs * float64(time.Second))
	}
	if t, err := http.ParseTime(h); err == nil {
		return max(time.Until(t), 0)
	}
	return 0
}

func sleepContext(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
