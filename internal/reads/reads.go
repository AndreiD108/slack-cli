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
	// LiveSince is when the feed last went live. ListedAt and UsersListedAt
	// are when the last complete conversations and users listings since the
	// daemon started began; zero before one.
	LiveSince     time.Time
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
	db := r.Store.Reader()
	row, ok, err := coverage.Get(ctx, db, s.TeamID, c.ID)
	if err != nil {
		return wire.Freshness{}, err
	}
	open, err := coverage.GapOpen(ctx, db, s.TeamID, c.ID)
	if err != nil {
		return wire.Freshness{}, err
	}
	live, _, err := r.Store.Checkpoint(ctx, s.TeamID, c.ID, store.LiveCheckpoint)
	if err != nil {
		return wire.Freshness{}, err
	}
	return block(s, c, row, ok, open, live), nil
}

// Freshness builds the history block of every conversation in cs, by id,
// from three team-wide reads instead of three per conversation; the blocks
// equal ConversationFreshness's.
func (r *Reader) Freshness(ctx context.Context, s Scope, cs []store.Conversation) (map[string]wire.Freshness, error) {
	db := r.Store.Reader()
	rows, err := coverage.Rows(ctx, db, s.TeamID)
	if err != nil {
		return nil, err
	}
	gaps, err := coverage.OpenGaps(ctx, db, s.TeamID)
	if err != nil {
		return nil, err
	}
	live, err := r.Store.Checkpoints(ctx, s.TeamID, store.LiveCheckpoint)
	if err != nil {
		return nil, err
	}
	out := make(map[string]wire.Freshness, len(cs))
	for _, c := range cs {
		row, ok := rows[c.ID]
		out[c.ID] = block(s, c, row, ok, len(gaps[c.ID]) > 0, live[c.ID])
	}
	return out, nil
}

// SearchFreshness omits recovery bookkeeping without claiming gap coverage is current.
func (r *Reader) SearchFreshness(ctx context.Context, s Scope, cs []store.Conversation) (map[string]wire.Freshness, error) {
	fresh, err := r.Freshness(ctx, s, cs)
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		f := fresh[c.ID]
		if f.State == wire.FreshGap || f.State == wire.FreshCurrent && f.GapPending {
			f.State = ""
			if c.Joined && !s.FeedLive {
				f.State = wire.FreshStale
			}
		}
		f.GapPending = false
		fresh[c.ID] = f
	}
	return fresh, nil
}

// block builds c's freshness block from its coverage row (ok false: none),
// whether a gap is open on it, and its live checkpoint.
func block(s Scope, c store.Conversation, row coverage.Row, ok, gapOpen bool, live string) wire.Freshness {
	row.ConversationID = c.ID
	newest := row.NewestTS
	if store.CompareTS(live, newest) > 0 {
		newest = live
	}
	return conversationBlock(row, ok, blockView{
		Joined: c.Joined, Public: c.Kind == store.KindChannel, FeedLive: s.FeedLive, NewestTS: newest, GapOpen: gapOpen,
		HistoryFloorTS: slackTS(s.History.Floor(store.UnjoinedPublic(c.Kind, c.Joined))),
	})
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
