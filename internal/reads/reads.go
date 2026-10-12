// Package reads answers the read commands from the local store: it maps
// rows to wire records, pages them with cursors, and attaches a freshness
// block per scope. It never calls Slack.
package reads

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Reader serves reads over one store.
type Reader struct {
	Store *store.Store
}

// Scope is the login a read acts for and the sync facts its freshness needs.
type Scope struct {
	Login     string
	UserID    string
	TeamID    string
	Workspace string // host, e.g. acme.slack.com; permalinks use it
	FeedLive  bool
	// SyncOff is wire.ReasonSyncDisabled or wire.ReasonLoginExpired when
	// sync is off for the login; "" while it syncs.
	SyncOff string
	// ListedAt and UsersListedAt are when the last complete conversations and
	// users listings since sync started began; zero before one.
	ListedAt      time.Time
	UsersListedAt time.Time
	// Refreshed is when the last complete refresh of each organization
	// resource started, keyed by its freshness scope; absent before one.
	Refreshed map[string]time.Time
	// History is the login's history settings; a conversation's floor comes
	// from them by its kind and membership.
	History auth.History
}

// conversation reads one conversation; a missing id is not_found naming
// the commands that find ids.
func (r *Reader) conversation(ctx context.Context, s Scope, id string) (store.Conversation, error) {
	c, err := r.Store.Conversation(ctx, s.TeamID, id)
	if errors.Is(err, store.ErrNotFound) {
		return c, failure.New(failure.NotFound, fmt.Sprintf("conversation %q is not in the archive", id),
			fmt.Sprintf("run `slack-cli conversations resolve %s` to find its id, or `slack-cli conversations list`", id))
	}
	return c, err
}

// ConversationFreshness builds the history block of conversation c.
func (r *Reader) ConversationFreshness(ctx context.Context, s Scope, c store.Conversation) (wire.Freshness, error) {
	row, ok, err := coverage.Get(ctx, r.Store.Reader(), s.TeamID, c.ID)
	if err != nil {
		return wire.Freshness{}, err
	}
	return conversationBlock(c, row, ok, s.History), nil
}

// Freshness builds the history block of every conversation in cs, by id,
// from one team-wide read; the blocks equal ConversationFreshness's.
func (r *Reader) Freshness(ctx context.Context, s Scope, cs []store.Conversation) (map[string]wire.Freshness, error) {
	rows, err := coverage.Rows(ctx, r.Store.Reader(), s.TeamID)
	if err != nil {
		return nil, err
	}
	out := make(map[string]wire.Freshness, len(cs))
	for _, c := range cs {
		row, ok := rows[c.ID]
		out[c.ID] = conversationBlock(c, row, ok, s.History)
	}
	return out, nil
}

func (s Scope) directory(scope string) wire.Freshness {
	var listed time.Time
	switch scope {
	case wire.ScopeConversations:
		listed = s.ListedAt
	case wire.ScopeMembers:
		listed = s.UsersListedAt
	default:
		listed = s.Refreshed[scope]
	}
	return directoryBlock(scope, listed)
}

// page trims rows fetched with limit+1 and reports whether more remain.
func page[T any](rows []T, limit int) ([]T, bool) {
	if len(rows) > limit {
		return rows[:limit], true
	}
	return rows, false
}

func cursor(raw, command, scope string) (wire.Cursor, error) {
	if raw == "" {
		return wire.Cursor{}, nil
	}
	return wire.DecodeCursor(raw, command, scope)
}

func unix(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}
