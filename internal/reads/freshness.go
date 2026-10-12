package reads

import (
	"context"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Present is a reply's freshness: the login block alone when sync is off,
// else the hydrating blocks; nil when there is nothing to add.
func (r *Reader) Present(ctx context.Context, s Scope, blocks ...wire.Freshness) ([]wire.Freshness, error) {
	if s.SyncOff != "" {
		newest, err := r.Store.ArchiveNewestTS(ctx, s.TeamID)
		if err != nil {
			return nil, err
		}
		return []wire.Freshness{{Scope: wire.ScopeLogin, State: wire.FreshStale, Reason: s.SyncOff, NewestTS: newest}}, nil
	}
	var out []wire.Freshness
	for _, b := range blocks {
		if b.State == wire.FreshHydrating {
			out = append(out, b)
		}
	}
	return out, nil
}

// conversationBlock is c's history block, hydrating while its history is
// still being fetched down to its floor. Unjoined public channels hydrate
// through rescans unless their history is off; partial and other
// non-member conversations are frozen and never hydrating.
func conversationBlock(c store.Conversation, row coverage.Row, ok bool, h auth.History) wire.Freshness {
	f := wire.Freshness{Scope: wire.ScopeConversation, Conversation: c.ID}
	unjoined := store.UnjoinedPublic(c.Kind, c.Joined)
	if !ok || row.State == coverage.Partial || !c.Joined && (!unjoined || h.UnjoinedOff()) {
		return f
	}
	if coverage.HistoryPending(&row, c.Joined, slackTS(h.Floor(unjoined))) {
		f.State, f.OldestTS = wire.FreshHydrating, row.OldestTS
	}
	return f
}

// directoryBlock is hydrating until the first complete listing of a
// directory or organization resource.
func directoryBlock(scope string, listedAt time.Time) wire.Freshness {
	f := wire.Freshness{Scope: scope}
	if listedAt.IsZero() {
		f.State = wire.FreshHydrating
	}
	return f
}

// slackTS is t as a Slack timestamp at second precision; "" for the zero time.
func slackTS(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return fmt.Sprintf("%010d.000000", t.Unix())
}
