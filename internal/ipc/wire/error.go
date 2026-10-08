// Package wire holds every type that crosses the daemon socket. The daemon's
// handlers and the CLI client both encode and decode through it; an endpoint's
// types live here, one file per endpoint group.
package wire

import (
	"encoding/json"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// ContentTypeJSON and ContentTypeNDJSON are the two body types on the socket.
const (
	ContentTypeJSON   = "application/json"
	ContentTypeNDJSON = "application/x-ndjson"
)

// ErrorEnvelope is the body of every non-2xx reply: the same shape the CLI
// writes to stderr, so the client can report it unchanged.
type ErrorEnvelope struct {
	Error ErrorBody `json:"error"`
}

// ErrorBody mirrors failure.Error.
type ErrorBody struct {
	Class    failure.Class  `json:"class"`
	Message  string         `json:"message"`
	NextStep string         `json:"next_step"`
	Details  map[string]any `json:"details,omitempty"`
}

var statusByClass = map[failure.Class]int{
	failure.Internal: http.StatusInternalServerError,
	failure.Usage:    http.StatusBadRequest,
	failure.Auth:     http.StatusUnauthorized,
	failure.Consent:  http.StatusForbidden,
	failure.NotFound: http.StatusNotFound,
	failure.Conflict: http.StatusConflict,
	failure.Remote:   http.StatusBadGateway,
	failure.Daemon:   http.StatusServiceUnavailable,
	failure.Canceled: 499,
}

// StatusFor returns the HTTP status a failure class is served with.
func StatusFor(class failure.Class) int {
	if status, ok := statusByClass[class]; ok {
		return status
	}
	return http.StatusInternalServerError
}

// WriteError serves err as an ErrorEnvelope with its class's status.
func WriteError(w http.ResponseWriter, err error) {
	f := failure.From(err)
	WriteErrorStatus(w, StatusFor(f.Class), f)
}

// WriteErrorStatus serves f as an ErrorEnvelope with an explicit status.
func WriteErrorStatus(w http.ResponseWriter, status int, f *failure.Error) {
	WriteJSON(w, status, ErrorEnvelope{Error: ErrorBody{
		Class: f.Class, Message: f.Message, NextStep: f.NextStep, Details: f.Details,
	}})
}

// WriteJSON serves v as a JSON body. An unencodable v becomes an internal
// error envelope instead of a truncated body.
func WriteJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		body, _ = json.Marshal(ErrorEnvelope{Error: ErrorBody{
			Class: failure.Internal, Message: "daemon could not encode its reply",
			NextStep: "rerun once; if it repeats, report it with the command line and this error",
			Details:  map[string]any{"cause": err.Error()},
		}})
	}
	w.Header().Set("Content-Type", ContentTypeJSON)
	w.WriteHeader(status)
	_, _ = w.Write(append(body, '\n'))
}
