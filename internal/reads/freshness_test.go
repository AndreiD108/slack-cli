package reads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestConversationBlockPerState(t *testing.T) {
	at := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)
	row := func(s coverage.State) coverage.Row {
		return coverage.Row{ConversationID: "C1", State: s, OldestTS: "100.000000", NewestTS: "200.000000", LastReconciledAt: at}
	}
	joined := blockView{Joined: true, Public: true, FeedLive: true, NewestTS: "250.000000"}
	for name, tc := range map[string]struct {
		row   coverage.Row
		ok    bool
		view  blockView
		state string
	}{
		"current with live feed": {row(coverage.Current), true, joined, wire.FreshCurrent},
		"current without feed":   {row(coverage.Current), true, blockView{Joined: true, Public: true}, wire.FreshStale},
		"hydrating":              {row(coverage.Hydrating), true, joined, wire.FreshHydrating},
		"stale":                  {row(coverage.Stale), true, joined, wire.FreshStale},
		"gap":                    {row(coverage.Gap), true, joined, wire.FreshGap},
		"partial":                {coverage.Row{ConversationID: "C1", State: coverage.Partial, Reason: coverage.ReasonLeftPrivate}, true, blockView{}, wire.FreshPartial},
		"no coverage row":        {coverage.Row{ConversationID: "C1"}, false, joined, wire.FreshStale},
		"unjoined current stays": {row(coverage.Current), true, blockView{Public: true}, wire.FreshCurrent},
	} {
		t.Run(name, func(t *testing.T) {
			f := conversationBlock(tc.row, tc.ok, tc.view)
			assert.Equal(t, tc.state, f.State)
			assert.Equal(t, wire.ScopeConversation, f.Scope)
			assert.Equal(t, "C1", f.Conversation)
		})
	}

	f := conversationBlock(row(coverage.Current), true, joined)
	assert.Equal(t, "100.000000", f.OldestTS)
	assert.Equal(t, "250.000000", f.NewestTS)
	assert.Equal(t, "2026-04-05T10:00:00Z", f.ReconciledAt)
	if assert.NotNil(t, f.OlderRemaining) {
		assert.True(t, *f.OlderRemaining)
	}
	assert.False(t, f.GapPending)
	assert.False(t, f.PartialByDesign)

	gap := conversationBlock(row(coverage.Gap), true, joined)
	assert.True(t, gap.GapPending, "a gap state is a pending gap")
	open := conversationBlock(row(coverage.Hydrating), true, blockView{Joined: true, GapOpen: true})
	assert.True(t, open.GapPending, "an open gap is reported in any state")

	r := row(coverage.Current)
	r.HistoryExhausted = true
	r.GapBefore = &coverage.Range{From: "150.000000", To: "180.000000"}
	f = conversationBlock(r, true, joined)
	assert.False(t, *f.OlderRemaining)
	assert.Equal(t, &wire.TSRange{From: "150.000000", To: "180.000000"}, f.GapBefore, "gap_before shows even when current")

	r = row(coverage.Current)
	r.HistoryExhausted, r.HistoryCapped = true, true
	f = conversationBlock(r, true, blockView{Joined: true, FeedLive: true, HistoryFloorTS: "100.000000"})
	assert.Equal(t, wire.FreshCurrent, f.State, "a capped conversation stays current")
	assert.True(t, *f.OlderRemaining, "older messages exist on Slack beyond the cap")
	assert.Equal(t, "100.000000", f.HistoryFloorTS)
	r.HistoryCapped = false
	f = conversationBlock(r, true, blockView{Joined: true, FeedLive: true, HistoryFloorTS: "100.000000"})
	assert.Empty(t, f.HistoryFloorTS, "the floor is named only when it stopped the history")

	r = row(coverage.Stale)
	r.LastRescanAt = at
	f = conversationBlock(r, true, blockView{Public: true})
	assert.True(t, f.PartialByDesign, "an unjoined public channel is partial by design")
	assert.Equal(t, "2026-04-05T10:00:00Z", f.RescannedAt)
	f = conversationBlock(r, true, blockView{Joined: false, Public: false})
	assert.False(t, f.PartialByDesign, "a left private channel is not partial by design")
}

func TestDirectoryBlock(t *testing.T) {
	at := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)
	live := at.Add(-time.Minute)
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeMembers, State: wire.FreshCurrent, ListedAt: "2026-04-05T10:00:00Z"},
		directoryBlock(wire.ScopeMembers, at, live, true))
	assert.Equal(t, wire.FreshCurrent, directoryBlock(wire.ScopeMembers, at, at, true).State, "listed as the feed went live")
	assert.Equal(t, wire.FreshStale, directoryBlock(wire.ScopeMembers, at, live, false).State, "feed off")
	assert.Equal(t, wire.FreshStale, directoryBlock(wire.ScopeMembers, at, at.Add(time.Second), true).State,
		"the feed went live after the listing started: changes while it was down may be missing")
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeConversations, State: wire.FreshStale},
		directoryBlock(wire.ScopeConversations, time.Time{}, time.Time{}, true), "no listing since start")
}

func TestScopeDirectoryPicksItsListing(t *testing.T) {
	at := time.Date(2026, 4, 5, 10, 0, 0, 0, time.UTC)
	s := Scope{FeedLive: true, LiveSince: at, ListedAt: at.Add(time.Minute)}
	assert.Equal(t, wire.FreshCurrent, s.directory(wire.ScopeConversations).State)
	assert.Equal(t, wire.FreshStale, s.directory(wire.ScopeMembers).State, "no users listing yet")
	s.UsersListedAt = at.Add(2 * time.Minute)
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeMembers, State: wire.FreshCurrent, ListedAt: "2026-04-05T10:02:00Z"},
		s.directory(wire.ScopeMembers))
}
