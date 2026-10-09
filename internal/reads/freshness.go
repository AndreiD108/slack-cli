package reads

import (
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// blockView is what a freshness block needs beyond the coverage row.
type blockView struct {
	Joined   bool
	Public   bool // a public channel; unjoined ones are partial by design
	FeedLive bool // the login's live feed is applying changes now
	// NewestTS is the newer of the row's newest_ts and the live checkpoint
	// (newest ts the feed applied or reconciliation proved).
	NewestTS       string
	GapOpen        bool
	HistoryFloorTS string // the login's history floor; "" without one
}

// conversationBlock builds a conversation's freshness block. A conversation without a
// coverage row (ok false) is stale. A joined conversation is current only
// while the feed is live: without it nothing applies Slack's changes. A
// history stopped by the login's history cap keeps older_remaining true and
// names the floor.
func conversationBlock(row coverage.Row, ok bool, v blockView) wire.Freshness {
	f := wire.Freshness{Scope: wire.ScopeConversation, Conversation: row.ConversationID, State: wire.FreshStale}
	if !ok {
		return f
	}
	f.State, f.Reason, f.OldestTS = string(row.State), row.Reason, row.OldestTS
	if row.State == coverage.Current && v.Joined && !v.FeedLive {
		f.State = wire.FreshStale
	}
	older := !row.HistoryExhausted || row.HistoryCapped
	f.OlderRemaining = &older
	if row.HistoryCapped {
		f.HistoryFloorTS = v.HistoryFloorTS
	}
	f.NewestTS = v.NewestTS
	f.ReconciledAt = rfc3339(row.LastReconciledAt)
	f.GapPending = v.GapOpen || row.State == coverage.Gap
	if row.GapBefore != nil {
		f.GapBefore = &wire.TSRange{From: row.GapBefore.From, To: row.GapBefore.To}
	}
	if !v.Joined && v.Public {
		f.PartialByDesign = true
		f.RescannedAt = rfc3339(row.LastRescanAt)
	}
	return f
}

// directoryBlock builds the block of the conversation or member directory:
// current when its last listing started while the feed was live, so the
// feed applied every change since; stale otherwise.
func directoryBlock(scope string, listedAt, liveSince time.Time, feedLive bool) wire.Freshness {
	f := wire.Freshness{Scope: scope, State: wire.FreshStale, ListedAt: rfc3339(listedAt)}
	if feedLive && !listedAt.IsZero() && !listedAt.Before(liveSince) {
		f.State = wire.FreshCurrent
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

func rfc3339(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}
