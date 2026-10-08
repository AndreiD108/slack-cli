// Package failure defines the structured error every slack-cli command
// reports on stderr, its stable classes, and their process exit codes.
package failure

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
)

// Class is the stable failure category, mirrored as an exit code.
type Class string

// Failure classes. The string values and exit codes are part of the output
// contract; never renumber or rename them.
const (
	Internal Class = "internal"
	Usage    Class = "usage"
	Auth     Class = "auth"
	Consent  Class = "consent"
	NotFound Class = "not_found"
	Conflict Class = "conflict"
	Remote   Class = "remote"
	Daemon   Class = "daemon"
	Canceled Class = "canceled"
)

var exitCodes = map[Class]int{
	Internal: 1,
	Usage:    2,
	Auth:     3,
	Consent:  4,
	NotFound: 5,
	Conflict: 6,
	Remote:   7,
	Daemon:   8,
	Canceled: 130,
}

// Classes lists every class in exit-code order.
func Classes() []Class {
	return []Class{Internal, Usage, Auth, Consent, NotFound, Conflict, Remote, Daemon, Canceled}
}

// ExitCode returns the process exit code for c; unknown classes map to Internal's.
func (c Class) ExitCode() int {
	if code, ok := exitCodes[c]; ok {
		return code
	}
	return exitCodes[Internal]
}

// Error is a structured failure. NextStep names the command or action that
// resolves it and is never empty.
type Error struct {
	Class    Class
	Message  string
	NextStep string
	Details  map[string]any
	cause    error
}

// New builds a failure. It panics on an empty nextStep: every failure must
// tell the agent what to do next.
func New(class Class, message, nextStep string) *Error {
	if nextStep == "" {
		panic(fmt.Sprintf("failure.New(%q, %q): empty nextStep", class, message))
	}
	return &Error{Class: class, Message: message, NextStep: nextStep}
}

// Wrap builds a failure that keeps err as its cause for errors.Is/As.
func Wrap(class Class, message, nextStep string, err error) *Error {
	e := New(class, message, nextStep)
	e.cause = err
	return e
}

// WithDetails returns a copy of e carrying details.
func (e *Error) WithDetails(details map[string]any) *Error {
	c := *e
	c.Details = details
	return &c
}

func (e *Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Class, e.Message)
}

func (e *Error) Unwrap() error { return e.cause }

// From converts any error to a failure. Errors that already carry a failure
// keep it; context cancellation becomes Canceled; anything else is Internal.
func From(err error) *Error {
	if e, ok := errors.AsType[*Error](err); ok {
		return e
	}
	if errors.Is(err, context.Canceled) {
		return Wrap(Canceled, "interrupted before completion", "rerun the command if the result is still needed", err)
	}
	return Wrap(Internal, "unexpected internal error", "rerun once; if it repeats, report it with the command line and this error", err).
		WithDetails(map[string]any{"cause": err.Error()})
}

// ExitCode returns the exit code for err; nil is success.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	return From(err).Class.ExitCode()
}

type document struct {
	Error body `json:"error"`
}

type body struct {
	Class    Class          `json:"class"`
	Message  string         `json:"message"`
	NextStep string         `json:"next_step"`
	Details  map[string]any `json:"details,omitempty"`
}

// Write encodes err as one JSON line on w, the stderr error contract. Details
// that cannot be encoded are dropped; class, message, and next step always
// survive, so the written class matches From(err).Class.
func Write(w io.Writer, err error) error {
	e := From(err)
	b := body{Class: e.Class, Message: e.Message, NextStep: e.NextStep, Details: e.Details}
	line, encErr := encode(b)
	if encErr != nil {
		b.Details = nil
		line, encErr = encode(b)
		if encErr != nil {
			return encErr
		}
	}
	_, writeErr := w.Write(line)
	return writeErr
}

func encode(b body) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(document{Error: b}); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
