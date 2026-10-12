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
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// capEnv is an env whose login has a history floor d before its start.
func capEnv(t *testing.T, d time.Duration) *env {
	t.Helper()
	e := newEnv(t)
	e.login.setFloor(e.now.Add(-d))
	return e
}

func TestFullPassStopsAtTheHistoryFloor(t *testing.T) {
	e := capEnv(t, days(60))
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 50, days(29), 0)
	inside := e.postSpread("C1", testUser, 100, days(59), days(31))
	below := e.postSpread("C1", testUser, 500, days(400), days(61))
	e.run(2)

	assert.Equal(t, 150, e.messages("C1"), "messages below the floor are not stored")
	assert.Zero(t, e.count("SELECT COUNT(*) FROM messages WHERE conversation_id = 'C1' AND ts < ?", slackTS(e.login.floor())))
	row := e.coverage("C1")
	assert.Equal(t, coverage.Stale, row.State, "a capped conversation is not partial")
	assert.True(t, row.HistoryExhausted)
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, slackTS(e.login.floor()), row.OldestTS, "coverage reaches the floor itself, a boundary")
	assert.Less(t, row.OldestTS, inside[0])
	assert.Greater(t, row.OldestTS, below[len(below)-1])

	calls := e.historyCalls("C1")
	require.Len(t, calls, 2, "window page, then the one full page that crossed the floor")
	raw, ok, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.HistoryCheckpoint)
	require.NoError(t, err)
	require.True(t, ok)
	var cur cursor
	require.NoError(t, json.Unmarshal([]byte(raw), &cur))
	assert.Equal(t, cursor{Pass: passFull, Floor: slackTS(e.login.floor())}, cur, "the cursor waits at the floor, not past it")

	e.run(2)
	assert.Len(t, e.historyCalls("C1"), 2, "a capped conversation is not planned again while the floor holds")
}

func TestRaisedFloorResumesTheCappedPassOnly(t *testing.T) {
	e := capEnv(t, days(60))
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Member: true, Created: created})
	e.postSpread("C1", testUser, 10, days(29), 0)
	e.postSpread("C1", testUser, 100, days(119), days(61))
	e.postSpread("C1", testUser, 100, days(400), days(121))
	e.postSpread("C2", testUser, 10, days(29), 0)
	e.run(2)
	require.True(t, e.coverage("C1").HistoryCapped)
	c2 := e.coverage("C2")
	require.True(t, c2.HistoryExhausted, "C2 ran out on Slack before the floor")
	require.False(t, c2.HistoryCapped)
	calls := len(e.historyCalls(""))

	e.login.setFloor(e.now.Add(-days(120)))
	e.run(2)
	assert.Equal(t, 110, e.messages("C1"), "messages between the floors are fetched")
	row := e.coverage("C1")
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, slackTS(e.login.floor()), row.OldestTS)
	assert.Len(t, e.historyCalls(""), calls+1, "one page, from the old floor down; C2 is left alone")
	assert.Equal(t, slackTS(e.now.Add(-days(60))), e.historyCalls("C1")[2].Get("latest"), "the resumed page starts at the old floor")

	e.login.setFloor(e.now.Add(-days(500)))
	e.run(2)
	row = e.coverage("C1")
	assert.Equal(t, 210, e.messages("C1"))
	assert.True(t, row.HistoryExhausted)
	assert.False(t, row.HistoryCapped, "Slack ran out before the floor: exhausted for real")
}

func TestLoweredFloorKeepsStoredRows(t *testing.T) {
	e := capEnv(t, days(120))
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 10, days(29), 0)
	e.postSpread("C1", testUser, 100, days(119), days(61))
	e.postSpread("C1", testUser, 100, days(400), days(121))
	e.run(2)
	require.Equal(t, 110, e.messages("C1"))
	calls := len(e.historyCalls("C1"))

	e.login.setFloor(e.now.Add(-days(60)))
	e.run(2)
	assert.Equal(t, 110, e.messages("C1"), "nothing is deleted")
	assert.Len(t, e.historyCalls("C1"), calls, "nothing is fetched")
	row := e.coverage("C1")
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, slackTS(e.now.Add(-days(120))), row.OldestTS, "coverage keeps the floor it reached")
}

func TestCrawlPastTheFloorStopsAtItsNextPage(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 10, days(29), 0)
	e.postSpread("C1", testUser, 999, days(200), days(31))
	e.postSpread("C1", testUser, 100, days(400), days(201))
	c := e.crawl(1)
	b := &bootstrap{c: c}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	h := &history{c: c, conversation: "C1", created: e.now.Add(-days(400)).Unix(), class: ClassWindow}
	for range 3 { // window page, finish window, first full page
		_, err := h.Step(t.Context())
		require.NoError(t, err)
	}
	require.Equal(t, 1009, e.messages("C1"), "the full pass is 200 days back before any floor exists")

	e.login.setFloor(e.now.Add(-days(60)))
	e.run(2)
	assert.Equal(t, 1009, e.messages("C1"), "the next page is below the floor: dropped, older rows kept")
	row := e.coverage("C1")
	assert.True(t, row.HistoryCapped)
	assert.Less(t, row.OldestTS, slackTS(e.login.floor()), "coverage stays where it reached")
}

func TestUnjoinedFullPassStopsAtTheFloor(t *testing.T) {
	e := capEnv(t, days(60))
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C2", testUser, 100, days(59), 0)
	e.postSpread("C2", testUser, 100, days(400), days(61))
	e.run(1)

	assert.Equal(t, 100, e.messages("C2"))
	row := e.coverage("C2")
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, slackTS(e.login.floor()), row.OldestTS)
	assert.False(t, row.LastRescanAt.IsZero(), "the first pass counts as a rescan")
}

func TestThreadsBelowTheFloorAreNotFetched(t *testing.T) {
	e := capEnv(t, days(120))
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	parent := e.ago(days(100), 1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: testUser, Text: "parent"})
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: e.ago(days(99), 2), User: testUser})
	e.run(1)
	require.Equal(t, 2, e.messages("C1"), "inside the floor, the parent and its reply are fetched")
	require.Len(t, e.srv.RequestsFor("conversations.replies"), 1)

	// The parent learns of a newer reply (as a history page or event would tell it).
	newer := e.ago(days(98), 3)
	require.NoError(t, e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), `UPDATE messages SET latest_reply = ?, reply_count = 2
			WHERE team_id = ? AND conversation_id = 'C1' AND ts = ?`, newer, testTeam, parent)
		return err
	}))
	targets, err := e.store.ThreadTargets(t.Context(), testTeam, "C1", "", 10)
	require.NoError(t, err)
	require.Len(t, targets, 1, "without a floor the parent is a target")
	convs, err := e.store.ThreadTargetConversations(t.Context(), testTeam, "")
	require.NoError(t, err)
	require.True(t, convs["C1"])

	floor := slackTS(e.now.Add(-days(60)))
	targets, err = e.store.ThreadTargets(t.Context(), testTeam, "C1", floor, 10)
	require.NoError(t, err)
	assert.Empty(t, targets, "a parent below the floor is no target, pending replies or not")
	convs, err = e.store.ThreadTargetConversations(t.Context(), testTeam, floor)
	require.NoError(t, err)
	assert.Empty(t, convs)

	e.login.setFloor(e.now.Add(-days(60)))
	e.run(1)
	assert.Len(t, e.srv.RequestsFor("conversations.replies"), 1, "the crawl under the raised floor fetches no replies")
}

func TestRejoinKeepsACappedRange(t *testing.T) {
	e := capEnv(t, days(60))
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 10, days(29), 0)
	e.postSpread("C1", testUser, 100, days(59), days(31))
	e.postSpread("C1", testUser, 100, days(400), days(61))
	e.run(2)
	require.True(t, e.coverage("C1").HistoryCapped)
	calls := len(e.historyCalls("C1"))

	rejoin(t, e.store, "C1")
	e.run(2)
	row := e.coverage("C1")
	assert.True(t, row.HistoryCapped, "the kept range's cap survives the new window pass")
	assert.True(t, row.HistoryExhausted)
	assert.Equal(t, slackTS(e.login.floor()), row.OldestTS)
	assert.Equal(t, 110, e.messages("C1"))
	assert.Len(t, e.historyCalls("C1"), calls+1, "one window page; the kept range is not fetched again")

	e.login.setFloor(e.now.Add(-days(500)))
	e.run(2)
	assert.Equal(t, 210, e.messages("C1"), "raising the floor after a rejoin still resumes the pass")
}

// unjoinedDays gives the login member history days and an unjoined override,
// both anchored at the env's start.
func unjoinedDays(e *env, member, unjoined int64) {
	e.login.setHistory(authreg.History{Days: member, UnjoinedDays: &unjoined, AnchorAt: e.now})
}

// spreadBothSides posts 10 messages in the last 29 days, 100 between 119 and
// 31 days back, and 100 between 400 and 121 days back.
func (e *env) spreadBothSides(conv string) {
	e.postSpread(conv, testUser, 10, days(29), 0)
	e.postSpread(conv, testUser, 100, days(119), days(31))
	e.postSpread(conv, testUser, 100, days(400), days(121))
}

func TestUnjoinedOverrideCapsOnlyUnjoinedChannels(t *testing.T) {
	e := newEnv(t)
	unjoinedDays(e, 120, 30)
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: created})
	e.spreadBothSides("C1")
	e.spreadBothSides("C2")
	e.run(2)

	assert.Equal(t, 110, e.messages("C1"), "the joined channel goes back the history days")
	assert.Equal(t, slackTS(e.now.Add(-days(120))), e.coverage("C1").OldestTS)
	assert.Equal(t, 10, e.messages("C2"), "the unjoined channel stops at its override")
	c2 := e.coverage("C2")
	assert.True(t, c2.HistoryCapped)
	assert.Equal(t, slackTS(e.now.Add(-days(30))), c2.OldestTS)

	got, _ := tiers(listCoverage(t, e), e.login.History())
	assert.Equal(t, wire.SyncProgress{Done: 1, Capped: 1}, got.Full, "the joined channel is done at its own floor")
	assert.Equal(t, wire.SyncProgress{Done: 1, Capped: 1}, got.Unjoined.History, "the unjoined channel is done at the override")
}

func TestUnjoinedOverrideZeroReadsNothingAndKeepsRows(t *testing.T) {
	e := newEnv(t)
	e.login.setHistory(authreg.History{Days: 120, AnchorAt: e.now})
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: created})
	e.postSpread("C2", testUser, 10, days(29), 0)
	e.run(1)
	require.Equal(t, 10, e.messages("C2"))
	calls := len(e.historyCalls(""))

	e.ws.AddConversation(fakeslack.SimConversation{ID: "C3", Kind: "channel", Created: created})
	e.postSpread("C3", testUser, 10, days(29), 0)
	e.login.rescan = time.Nanosecond // C2's rescan is due
	unjoinedDays(e, 120, 0)
	e.run(1)
	assert.Len(t, e.historyCalls(""), calls, "no first read of C3, no rescan of C2")
	assert.Equal(t, 10, e.messages("C2"), "stored rows stay")

	got, _ := tiers(listCoverage(t, e), e.login.History())
	assert.Equal(t, wire.SyncProgress{}, got.Unjoined.History, "no unjoined history is owed")
	assert.Empty(t, got.Unjoined.OldestRescanAt)
}

func TestRaisingOnlyTheUnjoinedOverrideReopensOnlyUnjoinedRows(t *testing.T) {
	e := newEnv(t)
	unjoinedDays(e, 60, 60)
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: created})
	e.spreadBothSides("C1")
	e.spreadBothSides("C2")
	e.run(2)
	require.True(t, e.coverage("C1").HistoryCapped)
	require.True(t, e.coverage("C2").HistoryCapped)
	joined := len(e.historyCalls("C1"))

	unjoinedDays(e, 60, 120)
	e.run(2)
	assert.Len(t, e.historyCalls("C1"), joined, "the joined channel's floor did not move")
	assert.Equal(t, slackTS(e.now.Add(-days(60))), e.coverage("C1").OldestTS)
	assert.Equal(t, 110, e.messages("C2"), "the unjoined channel resumes down to the raised override")
	c2 := e.coverage("C2")
	assert.True(t, c2.HistoryCapped)
	assert.Equal(t, slackTS(e.now.Add(-days(120))), c2.OldestTS)
}

func TestLeavingStopsTheDeeperCrawlWithoutDeleting(t *testing.T) {
	e := newEnv(t)
	unjoinedDays(e, 400, 30)
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.postSpread("C1", testUser, 10, days(29), 0)
	e.postSpread("C1", testUser, 999, days(200), days(31))
	e.postSpread("C1", testUser, 100, days(399), days(201))
	c := e.crawl(1)
	b := &bootstrap{c: c}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	h := &history{c: c, conversation: "C1", created: created, class: ClassWindow}
	for range 3 { // window page, finish window, first full page
		_, err := h.Step(t.Context())
		require.NoError(t, err)
	}
	require.Equal(t, 1009, e.messages("C1"), "joined, the full pass is 200 days back")

	e.ws.SetMember("C1", false)
	require.NoError(t, e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("C1", false)
		return err
	}))
	e.run(2)
	assert.Equal(t, 1009, e.messages("C1"), "unjoined, nothing below the override is fetched and nothing is deleted")
	row := e.coverage("C1")
	assert.True(t, row.HistoryCapped)
	assert.Less(t, row.OldestTS, slackTS(e.now.Add(-days(30))), "coverage keeps what the joined pass reached")

	got, _ := tiers(listCoverage(t, e), e.login.History())
	assert.Equal(t, wire.SyncProgress{Done: 1, Capped: 1}, got.Unjoined.History)
}

func listCoverage(t *testing.T, e *env) []coverage.Listed {
	t.Helper()
	rows, err := coverage.List(t.Context(), e.store.Reader(), testTeam)
	require.NoError(t, err)
	return rows
}

func TestRescanStaysAboveAShortUnjoinedOverride(t *testing.T) {
	e := newEnv(t)
	unjoinedDays(e, 60, 1)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(400)).Unix()})
	old := e.ago(days(10), 1)
	e.ws.Post("C2", fakeslack.SimMessage{TS: old, User: testUser, Text: "below the override"})
	e.ws.Post("C2", fakeslack.SimMessage{TS: e.ago(time.Hour, 2), User: testUser, Text: "recent"})
	e.runAt(e.now)
	require.Equal(t, 1, e.messages("C2"), "the first read stops at the override")
	floor := slackTS(e.now.Add(-days(1)))

	calls := len(e.historyCalls("C2"))
	e.runAt(e.now.Add(25 * time.Hour))
	rescans := e.historyCalls("C2")[calls:]
	require.Len(t, rescans, 1)
	assert.Equal(t, floor, rescans[0].Get("oldest"), "a rescan reads no older than the override")
	assert.Equal(t, 1, e.messages("C2"))

	// A rescan begun under a lower floor resumes under the current one.
	raw, err := json.Marshal(cursor{Pass: passRescan, Top: slackTS(e.now), Bottom: slackTS(e.now.Add(-RescanLookback))})
	require.NoError(t, err)
	require.NoError(t, e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C2", store.HistoryCheckpoint, string(raw))
	}))
	e.runAt(e.now.Add(26 * time.Hour))
	assert.Zero(t, e.count("SELECT COUNT(*) FROM messages WHERE conversation_id = 'C2' AND ts = ?", old),
		"the resumed rescan drops what is below the floor")
}
