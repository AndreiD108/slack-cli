package reads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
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
	f = conversationBlock(r, true, joined)
	assert.False(t, *f.OlderRemaining)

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

func TestFreshnessBatchEqualsPerConversation(t *testing.T) {
	r, sc := seeded(t)
	sc.History = auth.History{AnchorAt: time.Unix(1690000000, 0)}
	now := time.Unix(1700000100, 0)
	write(t, r.Store, func(tx *store.TeamTx) error {
		db := tx.SQL()
		for id, state := range map[string]coverage.State{"C1": coverage.Current, "C2": coverage.Stale, "G1": coverage.Hydrating} {
			if err := coverage.Ensure(tx.Context(), db, team, id, state, now); err != nil {
				return err
			}
		}
		if err := coverage.Reach(tx.Context(), db, team, "C1", ts(1), now); err != nil {
			return err
		}
		if err := coverage.Cap(tx.Context(), db, team, "C1", ts(1), now); err != nil {
			return err
		}
		if err := coverage.Reconciled(tx.Context(), db, team, "C1", 0, now); err != nil {
			return err
		}
		if _, err := coverage.OpenGap(tx.Context(), db, team, "G1", coverage.ReasonDisconnect, ts(3), now); err != nil {
			return err
		}
		return tx.SetCheckpoint("C1", store.LiveCheckpoint, ts(9))
	})
	convs, err := r.Store.Conversations(t.Context(), team, store.ConversationFilter{})
	require.NoError(t, err)
	require.Len(t, convs, 4)

	batch, err := r.Freshness(t.Context(), sc, convs)
	require.NoError(t, err)
	require.Len(t, batch, 4)
	for _, c := range convs {
		single, err := r.ConversationFreshness(t.Context(), sc, c)
		require.NoError(t, err)
		assert.Equal(t, single, batch[c.ID], c.ID)
	}
	assert.Equal(t, ts(9), batch["C1"].NewestTS, "the live checkpoint wins over newest_ts")
	assert.Equal(t, "1690000000.000000", batch["C1"].HistoryFloorTS)
	assert.True(t, batch["G1"].GapPending)
	assert.Equal(t, wire.FreshStale, batch["C2"].State)
}

func TestHistoryFloorFollowsTheConversationKind(t *testing.T) {
	anchor := time.Unix(1700000000, 0)
	thirty := int64(30)
	s := Scope{FeedLive: true, History: auth.History{Days: 365, UnjoinedDays: &thirty, AnchorAt: anchor}}
	capped := coverage.Row{State: coverage.Stale, HistoryExhausted: true, HistoryCapped: true, OldestTS: "1600000000.000000"}
	floor := func(n int64) string { return slackTS(anchor.Add(-time.Duration(n) * 24 * time.Hour)) }
	for _, tc := range []struct {
		name string
		c    store.Conversation
		want string
	}{
		{"unjoined public channel", store.Conversation{ID: "C1", Kind: store.KindChannel}, floor(30)},
		{"joined public channel", store.Conversation{ID: "C2", Kind: store.KindChannel, Joined: true}, floor(365)},
		{"left private channel", store.Conversation{ID: "G1", Kind: store.KindPrivate}, floor(365)},
		{"direct message", store.Conversation{ID: "D1", Kind: store.KindDM, Joined: true}, floor(365)},
	} {
		assert.Equal(t, tc.want, block(s, tc.c, capped, true, false, "").HistoryFloorTS, tc.name)
	}
}
