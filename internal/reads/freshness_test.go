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

func TestConversationBlockHydratesUntilHistoryReachesItsFloor(t *testing.T) {
	anchor := time.Unix(1700000000, 0)
	h := auth.History{Days: 60, AnchorAt: anchor}
	floor := slackTS(h.Floor(false))
	joined := store.Conversation{ID: "C1", Kind: store.KindChannel, Joined: true}
	unjoined := store.Conversation{ID: "C1", Kind: store.KindChannel}
	left := store.Conversation{ID: "C1", Kind: store.KindPrivate}
	off := int64(0)
	for name, tc := range map[string]struct {
		c         store.Conversation
		row       coverage.Row
		ok        bool
		h         auth.History
		hydrating bool
	}{
		"first window":                {joined, coverage.Row{State: coverage.Hydrating, OldestTS: "1699000000.000000"}, true, h, true},
		"window done, older history":  {joined, coverage.Row{State: coverage.Stale, OldestTS: "1699000000.000000"}, true, h, true},
		"exhausted":                   {joined, coverage.Row{State: coverage.Current, HistoryExhausted: true}, true, h, false},
		"gap with history done":       {joined, coverage.Row{State: coverage.Gap, HistoryExhausted: true}, true, h, false},
		"stale with history done":     {joined, coverage.Row{State: coverage.Stale, HistoryExhausted: true}, true, h, false},
		"capped at the floor":         {joined, coverage.Row{State: coverage.Current, HistoryExhausted: true, HistoryCapped: true, OldestTS: floor}, true, h, false},
		"capped above a lower floor":  {joined, coverage.Row{State: coverage.Current, HistoryExhausted: true, HistoryCapped: true, OldestTS: "1699999999.000000"}, true, h, true},
		"plan limit":                  {joined, coverage.Row{State: coverage.Partial, Reason: coverage.ReasonPlanLimit, HistoryExhausted: true}, true, h, false},
		"no coverage row":             {joined, coverage.Row{}, false, h, false},
		"unjoined before rescan":      {unjoined, coverage.Row{State: coverage.Stale}, true, h, true},
		"unjoined rescanned and done": {unjoined, coverage.Row{State: coverage.Stale, NewestTS: "1699000000.000000", HistoryExhausted: true}, true, h, false},
		"unjoined history off":        {unjoined, coverage.Row{State: coverage.Stale}, true, auth.History{Days: 60, UnjoinedDays: &off, AnchorAt: anchor}, false},
		"unjoined not member":         {unjoined, coverage.Row{State: coverage.Partial, Reason: coverage.ReasonNotMember}, true, h, false},
		"left private channel":        {left, coverage.Row{State: coverage.Partial, Reason: coverage.ReasonLeftPrivate}, true, h, false},
		"left private, not frozen":    {left, coverage.Row{State: coverage.Stale}, true, h, false},
	} {
		t.Run(name, func(t *testing.T) {
			tc.row.ConversationID = "C1"
			f := conversationBlock(tc.c, tc.row, tc.ok, tc.h)
			assert.Equal(t, wire.ScopeConversation, f.Scope)
			assert.Equal(t, "C1", f.Conversation)
			if !tc.hydrating {
				assert.Empty(t, f.State)
				return
			}
			assert.Equal(t, wire.FreshHydrating, f.State)
			assert.Equal(t, tc.row.OldestTS, f.OldestTS)
		})
	}
}

func TestHistoryFloorFollowsTheConversationKind(t *testing.T) {
	anchor := time.Unix(1700000000, 0)
	thirty := int64(30)
	h := auth.History{Days: 365, UnjoinedDays: &thirty, AnchorAt: anchor}
	capped := coverage.Row{
		State: coverage.Stale, HistoryExhausted: true, HistoryCapped: true, NewestTS: "1700000000.000000",
		OldestTS: slackTS(anchor.Add(-30 * 24 * time.Hour)),
	}
	unjoined := conversationBlock(store.Conversation{ID: "C1", Kind: store.KindChannel}, capped, true, h)
	assert.Empty(t, unjoined.State, "an unjoined public channel stops at the unjoined floor")
	joined := conversationBlock(store.Conversation{ID: "C2", Kind: store.KindChannel, Joined: true}, capped, true, h)
	assert.Equal(t, wire.FreshHydrating, joined.State, "a joined channel keeps fetching to the member floor")
}

func TestDirectoryBlockHydratesUntilTheFirstListing(t *testing.T) {
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeMembers, State: wire.FreshHydrating}, directoryBlock(wire.ScopeMembers, time.Time{}))
	assert.Empty(t, directoryBlock(wire.ScopeMembers, time.Unix(1700000000, 0)).State)
}

func TestScopeDirectoryPicksItsListing(t *testing.T) {
	at := time.Unix(1700000000, 0)
	s := Scope{ListedAt: at, Refreshed: map[string]time.Time{wire.ScopeSaved: at}}
	assert.Empty(t, s.directory(wire.ScopeConversations).State)
	assert.Equal(t, wire.FreshHydrating, s.directory(wire.ScopeMembers).State, "no users listing yet")
	assert.Empty(t, s.directory(wire.ScopeSaved).State)
	assert.Equal(t, wire.FreshHydrating, s.directory(wire.ScopeSections).State)
}

func TestPresentKeepsOnlyHydratingBlocks(t *testing.T) {
	r, sc := seeded(t)
	hydrating := wire.Freshness{Scope: wire.ScopeConversation, Conversation: "C1", State: wire.FreshHydrating, OldestTS: ts(1)}
	got, err := r.Present(t.Context(), sc, wire.Freshness{Scope: wire.ScopeMembers}, hydrating)
	require.NoError(t, err)
	assert.Equal(t, []wire.Freshness{hydrating}, got)

	got, err = r.Present(t.Context(), sc, wire.Freshness{Scope: wire.ScopeMembers})
	require.NoError(t, err)
	assert.Nil(t, got, "nothing to add omits the field")
}

func TestPresentWithSyncOffIsOneLoginBlock(t *testing.T) {
	r, sc := seeded(t)
	for _, reason := range []string{wire.ReasonSyncDisabled, wire.ReasonLoginExpired} {
		sc.SyncOff = reason
		got, err := r.Present(t.Context(), sc, wire.Freshness{Scope: wire.ScopeConversation, Conversation: "C1", State: wire.FreshHydrating})
		require.NoError(t, err)
		assert.Equal(t, []wire.Freshness{{Scope: wire.ScopeLogin, State: wire.FreshStale, Reason: reason, NewestTS: ts(8)}}, got)
	}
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
		if err := coverage.FinishWindow(tx.Context(), db, team, "C1", ts(1), now); err != nil {
			return err
		}
		if err := coverage.Cap(tx.Context(), db, team, "C1", "1690000000.000000", now); err != nil {
			return err
		}
		return coverage.Reach(tx.Context(), db, team, "G1", ts(3), now)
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
	assert.Empty(t, batch["C1"].State, "capped at its floor")
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeConversation, Conversation: "G1", State: wire.FreshHydrating, OldestTS: ts(3)}, batch["G1"])
	assert.Equal(t, wire.FreshHydrating, batch["C2"].State, "an unjoined public channel before its first rescan")
}
