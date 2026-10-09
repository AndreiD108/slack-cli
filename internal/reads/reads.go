// Package reads answers the read commands from the local store: it maps
// rows to wire records, pages them with cursors, and attaches a freshness
// block per scope. It never calls Slack.
package reads

import (
	"context"
	"errors"
	"fmt"
	"time"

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
	TeamID    string
	Workspace string // host, e.g. acme.slack.com; permalinks use it
	FeedLive  bool
	// LiveSince is when the feed last went live. ListedAt and UsersListedAt
	// are when the last complete conversations and users listings since the
	// daemon started began; zero before one.
	LiveSince     time.Time
	ListedAt      time.Time
	UsersListedAt time.Time
	// Refreshed is when the last complete refresh of each organization
	// resource started, keyed by its freshness scope; absent before one.
	Refreshed map[string]time.Time
	// HistoryFloor is the oldest time the login's history passes fetch; zero
	// means no floor.
	HistoryFloor time.Time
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
	db := r.Store.Reader()
	row, ok, err := coverage.Get(ctx, db, s.TeamID, c.ID)
	if err != nil {
		return wire.Freshness{}, err
	}
	row.ConversationID = c.ID
	open, err := coverage.GapOpen(ctx, db, s.TeamID, c.ID)
	if err != nil {
		return wire.Freshness{}, err
	}
	live, _, err := r.Store.Checkpoint(ctx, s.TeamID, c.ID, store.LiveCheckpoint)
	if err != nil {
		return wire.Freshness{}, err
	}
	newest := row.NewestTS
	if store.CompareTS(live, newest) > 0 {
		newest = live
	}
	return conversationBlock(row, ok, blockView{
		Joined: c.Joined, Public: c.Kind == store.KindChannel, FeedLive: s.FeedLive, NewestTS: newest, GapOpen: open,
		HistoryFloorTS: slackTS(s.HistoryFloor),
	}), nil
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
	return directoryBlock(scope, listed, s.LiveSince, s.FeedLive)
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
