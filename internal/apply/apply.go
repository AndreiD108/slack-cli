// Package apply is the one path from a normalized change to the store and
// the event bus. Each event kind has one registered handler that writes the
// change inside a team transaction; Apply publishes the handler's events
// after the commit. The websocket feed is one caller; writes made by
// commands apply the events they synthesize through the same handlers.
package apply

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Event is one change to apply: its kind (Slack's event type, or the
// message subtype for changes to another message) and Slack's JSON.
type Event struct {
	Kind string
	Raw  json.RawMessage
}

// Target is the login a change applies to.
type Target struct {
	Login     string
	Workspace string
	TeamID    string
	UserID    string // the login's own member id
	Scope     store.Scope
}

// Env is what a handler works with: the open transaction and the login's
// own member id.
type Env struct {
	Tx   *store.TeamTx
	Self string
}

// Result is what a handler did.
type Result struct {
	// Events are published after the commit; Apply fills login, workspace,
	// and team.
	Events []bus.Event
	// Unknown is a conversation the event named that the store does not
	// hold; a conversations listing picks it up.
	Unknown string
	// Refresh: the event left a resource incomplete; the caller re-reads it.
	Refresh bool
}

// Handler writes one event kind inside tx.
type Handler func(env Env, ev Event) (Result, error)

// ErrUnhandled means no handler is registered for the event's kind.
var ErrUnhandled = errors.New("no handler for event kind")

// Registry maps event kinds to handlers.
type Registry struct {
	handlers map[string]Handler
}

// NewRegistry returns an empty registry; Slack returns one with the
// built-in Slack event handlers.
func NewRegistry() *Registry { return &Registry{handlers: map[string]Handler{}} }

// Register adds h for kind; a second handler for one kind panics.
func (r *Registry) Register(kind string, h Handler) {
	if _, ok := r.handlers[kind]; ok {
		panic("apply: second handler for " + kind)
	}
	r.handlers[kind] = h
}

// Handles reports whether kind has a handler.
func (r *Registry) Handles(kind string) bool {
	_, ok := r.handlers[kind]
	return ok
}

// Applier applies events to one store and publishes them on one bus.
type Applier struct {
	store *store.Store
	bus   *bus.Bus
	reg   *Registry
}

// New builds an Applier; a nil bus publishes nothing.
func New(st *store.Store, b *bus.Bus, reg *Registry) *Applier {
	return &Applier{store: st, bus: b, reg: reg}
}

// Handles reports whether kind has a handler.
func (a *Applier) Handles(kind string) bool { return a.reg.Handles(kind) }

// Apply writes ev for t in one transaction, then publishes its events. A
// write under a replaced session fails with store.ErrStaleGeneration.
func (a *Applier) Apply(ctx context.Context, t Target, ev Event) (Result, error) {
	h, ok := a.reg.handlers[ev.Kind]
	if !ok {
		return Result{}, fmt.Errorf("%w %q", ErrUnhandled, ev.Kind)
	}
	var res Result
	if err := a.store.WriteTeam(ctx, t.Scope, func(tx *store.TeamTx) error {
		var err error
		res, err = h(Env{Tx: tx, Self: t.UserID}, ev)
		return err
	}); err != nil {
		return Result{}, err
	}
	for _, e := range res.Events {
		e.Login, e.Workspace, e.TeamID, e.UserID = t.Login, t.Workspace, t.TeamID, t.UserID
		a.bus.Publish(e)
	}
	return res, nil
}

// published is the bus event for one change of kind on a message.
func published(kind, conversation, thread, ts string, payload json.RawMessage) bus.Event {
	return bus.Event{Kind: kind, Conversation: conversation, Thread: thread, TS: ts, Payload: payload}
}
