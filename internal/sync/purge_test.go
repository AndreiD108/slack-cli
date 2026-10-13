package sync

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestRecoveryNeverPagesBelowTheHistoryFloor(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.noSearch()
	e.noThreadsView()
	floor := e.now.Add(-days(1))
	e.login.setFloor(floor)
	e.openGap("C1", msgs[0], time.Now())
	before := len(e.historyCalls("C1"))

	e.liveRun()

	calls := e.historyCalls("C1")[before:]
	require.Len(t, calls, 1, "one reconcile page; it covered the whole repair window above the floor")
	assert.Equal(t, floorTS(floor), calls[0].Get("oldest"), "a gap older than the floor pages down to the floor only")

	e.openGap("C1", msgs[5], time.Now())
	before = len(e.historyCalls("C1"))
	e.liveRun()
	calls = e.historyCalls("C1")[before:]
	require.Len(t, calls, 2, "one reconcile page and one repair page")
	assert.Equal(t, msgs[5], calls[0].Get("oldest"))
	assert.Equal(t, floorTS(floor), calls[1].Get("oldest"), "the re-read stops at a nearer floor")
	assert.Equal(t, floorTS(floor), e.repairCursor("C1").Bottom)
}

func TestClampCursorsRaisesBoundsBelowTheCutoff(t *testing.T) {
	e := newEnv(t)
	cut := "1700000500.000000"
	seeds := map[string]cursor{
		"C1": {Pass: "segment", Top: "1700000900.000000", Floor: "1700000100.000000"},
		"C2": {Pass: "rescan", Top: "1700000900.000000", Bottom: "1700000200.000000", Floor: "1700000800.000000"},
		"C3": {Pass: "segment", Floor: "1700000800.000000", Keep: &kept{Newest: "1700000400.000000", Oldest: "1700000100.000000"}},
		"C4": {Pass: "segment", Floor: "1700000800.000000", Keep: &kept{Newest: "1700000700.000000", Oldest: "1700000100.000000"}},
		"C5": {Pass: "segment", Floor: "1700000100.000000"},
	}
	e.write(func(tx *store.TeamTx) error {
		for conv, c := range seeds {
			raw, err := json.Marshal(c)
			require.NoError(t, err)
			if err := tx.SetCheckpoint(conv, store.HistoryCheckpoint, string(raw)); err != nil {
				return err
			}
		}
		return nil
	})

	e.write(func(tx *store.TeamTx) error {
		return ClampCursors(tx, map[string]string{"C1": cut, "C2": cut, "C3": cut, "C4": cut})
	})

	got := func(conv string) cursor {
		raw, ok, err := e.store.Checkpoint(t.Context(), testTeam, conv, store.HistoryCheckpoint)
		require.NoError(t, err)
		require.True(t, ok)
		var c cursor
		require.NoError(t, json.Unmarshal([]byte(raw), &c))
		return c
	}
	assert.Equal(t, cursor{Pass: "segment", Top: "1700000900.000000", Floor: cut}, got("C1"), "the pass resumes at the cutoff, not paged")
	assert.Equal(t, cut, got("C2").Bottom, "a rescan stops at the cutoff")
	assert.Equal(t, "1700000800.000000", got("C2").Floor, "a position above the cutoff stays")
	assert.Nil(t, got("C3").Keep, "a kept range wholly below the cutoff is gone")
	assert.Equal(t, &kept{Newest: "1700000700.000000", Oldest: cut, Exhausted: true, Capped: true}, got("C4").Keep,
		"a kept range across the cutoff now ends at it, capped")
	assert.Equal(t, seeds["C5"], got("C5"), "a conversation the purge did not touch keeps its cursor")
}

func TestPurgeCutoffsFollowTheEffectiveFloors(t *testing.T) {
	anchor := time.Unix(1_800_000_000, 0)
	seven, zero := int64(7), int64(0)

	c := PurgeCutoffs(authreg.History{Days: 90, UnjoinedDays: &seven, AnchorAt: anchor})
	assert.Equal(t, floorTS(anchor.Add(-days(90))), c.Member)
	assert.Equal(t, floorTS(anchor.Add(-days(7))), c.Unjoined)
	assert.False(t, c.UnjoinedAll)

	c = PurgeCutoffs(authreg.History{Days: 90, UnjoinedDays: &zero, AnchorAt: anchor})
	assert.True(t, c.UnjoinedAll, "override 0 empties unjoined channels")

	c = PurgeCutoffs(authreg.History{Days: 90, UnjoinedDays: nil, AnchorAt: anchor})
	assert.Equal(t, c.Member, c.Unjoined, "no override: unjoined channels share the member floor")
}

func TestPurgeMidHydrationFinishesDownToTheCutoff(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	posted := append(e.postSpread("C1", testUser, 10, days(29), 0), e.postSpread("C1", testUser, 999, days(90), days(31))...)
	posted = append(posted, e.postSpread("C1", testUser, 100, days(200), days(91))...)
	e.login.setFloor(e.now.Add(-days(300)))
	c := e.crawl(1)
	b := &bootstrap{c: c}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	h := &history{c: c, conversation: "C1", created: e.now.Add(-days(400)).Unix()}
	_, err := h.Step(t.Context())
	require.NoError(t, err)
	require.Equal(t, coverage.Hydrating, e.coverage("C1").State)
	require.Less(t, e.messages("C1"), len(posted), "the first page did not reach the end")

	floor := e.now.Add(-days(60))
	cut := floorTS(floor)
	e.login.setFloor(floor)
	e.write(func(tx *store.TeamTx) error {
		purged, err := tx.PurgeOlder(PurgeCutoffs(e.login.History()))
		if err != nil {
			return err
		}
		return ClampCursors(tx, purged.Cutoffs)
	})
	e.run(2)

	kept := 0
	for _, ts := range posted {
		if store.CompareTS(ts, cut) >= 0 {
			kept++
		}
	}
	assert.Equal(t, kept, e.messages("C1"), "every retained message is stored, none below the cutoff")
	assert.Zero(t, e.count("SELECT COUNT(*) FROM messages WHERE conversation_id = 'C1' AND ts < ?", cut))
	row := e.coverage("C1")
	assert.NotEqual(t, coverage.Hydrating, row.State)
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, cut, row.OldestTS)
}
