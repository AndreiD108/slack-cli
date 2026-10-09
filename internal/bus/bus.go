// Package bus carries applied changes from the store writers to in-daemon
// watchers. Publish runs after the change commits, so a subscriber never
// sees a change the store does not hold.
package bus

import (
	"encoding/json"
	"sync"
)

// Event is one applied change.
type Event struct {
	Kind         string          `json:"kind"` // the applied event kind, e.g. message, reaction_added
	Login        string          `json:"login"`
	Workspace    string          `json:"workspace"`
	TeamID       string          `json:"team_id"`
	UserID       string          `json:"user_id"` // the login's own member id
	Conversation string          `json:"conversation,omitempty"`
	Thread       string          `json:"thread,omitempty"` // parent ts when the change is in a thread
	TS           string          `json:"ts,omitempty"`     // the message the change is about
	Payload      json.RawMessage `json:"payload,omitempty"`
}

// Bus fans events out to subscribers. The zero value is not usable; use New.
type Bus struct {
	mu   sync.RWMutex
	next int
	subs map[int]func(Event)
}

// New returns an empty Bus.
func New() *Bus { return &Bus{subs: map[int]func(Event){}} }

// Subscribe registers fn for every later event and returns its cancel.
// fn runs on the publisher's goroutine and must not block: Slack ingestion
// waits for it.
func (b *Bus) Subscribe(fn func(Event)) (cancel func()) {
	b.mu.Lock()
	defer b.mu.Unlock()
	id := b.next
	b.next++
	b.subs[id] = fn
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		delete(b.subs, id)
	}
}

// Len is the number of subscribers.
func (b *Bus) Len() int {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return len(b.subs)
}

// Publish delivers e to every subscriber. A nil Bus drops it.
func (b *Bus) Publish(e Event) {
	if b == nil {
		return
	}
	b.mu.RLock()
	defer b.mu.RUnlock()
	for _, fn := range b.subs {
		fn(e)
	}
}
