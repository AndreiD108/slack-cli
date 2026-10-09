package slackapi

import (
	"errors"
	"fmt"
	"time"
)

// ErrSessionInvalid matches every error meaning the login's xoxc/d pair no
// longer works; the auth layer turns it into expired-login state.
var ErrSessionInvalid = errors.New("slackapi: session invalid")

// ErrSessionReplaced means the login's session is no longer the generation
// the context pinned; the request was not sent.
var ErrSessionReplaced = errors.New("slackapi: session replaced; request not sent")

// sessionCodes are the ok:false codes that mean the session itself is dead.
var sessionCodes = map[string]bool{
	"invalid_auth":     true,
	"not_authed":       true,
	"account_inactive": true,
	"token_revoked":    true,
}

// SlackError is an ok:false reply. Code is Slack's error string.
type SlackError struct {
	Method string
	Code   string
}

func (e *SlackError) Error() string {
	return fmt.Sprintf("slackapi: %s: slack error %s", e.Method, e.Code)
}

// SessionInvalidError is an ok:false reply whose code is in sessionCodes.
// Generation is the credential generation the request used.
type SessionInvalidError struct {
	Method     string
	Code       string
	Generation uint64
}

func (e *SessionInvalidError) Error() string {
	return fmt.Sprintf("slackapi: %s: session invalid (%s)", e.Method, e.Code)
}

// Is matches ErrSessionInvalid.
func (e *SessionInvalidError) Is(target error) bool { return target == ErrSessionInvalid }

// RateLimitedError reports a 429 the client did not wait out: any 429 on a
// mutation, or a read whose Retry-After exceeds the retry budget. Slack did
// not accept the request.
type RateLimitedError struct {
	Method     string
	RetryAfter time.Duration
}

func (e *RateLimitedError) Error() string {
	return fmt.Sprintf("slackapi: %s: rate limited, retry after %s", e.Method, e.RetryAfter)
}

// TransportError is a failure with no usable Slack reply: a connection error,
// an unexpected HTTP status, or a body that is not a Slack envelope. A read
// returns it after retries run out; a mutation returns it only when the
// request was never written, so Slack did not receive it.
type TransportError struct {
	Method string
	Status int // 0 when no response arrived
	Reason string
	Err    error
}

func (e *TransportError) Error() string {
	msg := "slackapi: " + e.Method + ": " + e.Reason
	if e.Status != 0 {
		msg += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Err != nil {
		msg += ": " + Redact(e.Err.Error())
	}
	return msg
}

func (e *TransportError) Unwrap() error { return e.Err }

// AmbiguousError reports a mutation that may or may not have reached Slack:
// the request was written but no definitive reply came back. The caller must
// check Slack's state before any retry.
type AmbiguousError struct {
	Method string
	Status int // 0 when no response arrived
	Err    error
}

func (e *AmbiguousError) Error() string {
	msg := "slackapi: " + e.Method + ": outcome unknown, Slack may have applied the change"
	if e.Status != 0 {
		msg += fmt.Sprintf(" (HTTP %d)", e.Status)
	}
	if e.Err != nil {
		msg += ": " + Redact(e.Err.Error())
	}
	return msg
}

func (e *AmbiguousError) Unwrap() error { return e.Err }
