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

func TestSegmentDays(t *testing.T) {
	for _, tc := range []struct {
		name          string
		days, minDays int64
		floored       bool
		want          []int64
	}{
		{"default", 60, 60, true, []int64{7, 30}},
		{"past the minimum", 200, 60, true, []int64{7, 30, 60}},
		{"just under four minimums", 239, 60, true, []int64{7, 30, 60}},
		{"four minimums", 240, 60, true, []int64{7, 30, 60, 120}},
		{"a year", 365, 60, true, []int64{7, 30, 60, 120}},
		{"raised minimum", 300, 90, true, []int64{7, 30, 90}},
		{"raised minimum at the floor", 90, 90, true, []int64{7, 30}},
		{"minimum equal to a month", 120, 30, true, []int64{7, 30, 60}},
		{"floor inside the month", 20, 60, true, []int64{7}},
		{"no floor", 0, 60, false, []int64{7, 30, 60}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, segmentDays(tc.days, tc.minDays, tc.floored))
		})
	}
}

func TestSegmentsEndAtTheMemberFloor(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	segs := segments(authreg.History{Days: 60, AnchorAt: now}, now)
	require.Len(t, segs, 3)
	assert.Equal(t, segment{days: 7, bottom: slackTS(now.Add(-days(7)))}, segs[0])
	assert.Equal(t, segment{days: 30, bottom: slackTS(now.Add(-days(30)))}, segs[1])
	assert.Equal(t, segment{days: 60}, segs[2], "the floor caps the last segment")
}

// historyOrder is the conversation of every history and replies call, in
// order; replies are marked with a "+" suffix.
func (e *env) historyOrder() []string {
	var out []string
	for _, r := range e.srv.Requests() {
		switch r.Method {
		case "conversations.history":
			out = append(out, r.Form.Get("channel"))
		case "conversations.replies":
			out = append(out, r.Form.Get("channel")+"+")
		}
	}
	return out
}

func TestSegmentsRotateGroupsAndLeaveUnjoinedLast(t *testing.T) {
	e := newEnv(t)
	e.login.setHistory(authreg.History{Days: 60, AnchorAt: e.now})
	created := e.now.Add(-days(400)).Unix()
	for _, c := range []fakeslack.SimConversation{
		{ID: "D1", Kind: "im", Peer: "U2", Created: created},
		{ID: "D2", Kind: "im", Peer: "U3", Created: created},
		{ID: "C1", Kind: "channel", Member: true, Created: created},
		{ID: "C2", Kind: "channel", Member: true, Created: created},
		{ID: "U1", Kind: "channel", Created: created},
	} {
		e.ws.AddConversation(c)
	}
	for _, conv := range []string{"D1", "D2", "C1", "C2"} {
		e.postSpread(conv, testUser, 1000, days(6), 0)
		e.postSpread(conv, testUser, 1000, days(25), days(8))
		e.postSpread(conv, testUser, 10, days(55), days(35))
	}
	for _, conv := range []string{"D1", "C1"} {
		e.ws.Post(conv, fakeslack.SimMessage{TS: e.ago(time.Minute, 7), User: testUser, Text: "newest"})
	}
	e.postSpread("U1", testUser, 10, days(20), 0)
	e.run(1)

	assert.Equal(t, []string{
		"D1", "D2", "D1", "D2", // 7 days: DMs page by page, alternating
		"C1", "C2", "C1", "C2", // then channels
		"D1", "D2", "C1", "C2", // 30 days: the rest of each, DMs first
		"U1", // unjoined after every member segment
	}, e.historyOrder())
	for _, conv := range []string{"D1", "D2", "C1", "C2"} {
		row := e.coverage(conv)
		assert.True(t, row.HistoryExhausted, conv)
	}
}

// bootstrapped is a crawl whose conversation listing is done.
func (e *env) bootstrapped() *crawl {
	e.t.Helper()
	c := e.crawl(1)
	b := &bootstrap{c: c}
	for done := false; !done; {
		var err error
		done, err = b.Step(e.t.Context())
		require.NoError(e.t, err)
	}
	return c
}

func unitKeys(units []Unit) []string {
	out := make([]string, len(units))
	for i, u := range units {
		out[i] = u.Key()
	}
	return out
}

func TestRingOrderSurvivesANewCrawl(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(400)).Unix()
	for i, id := range []string{"D1", "D2", "D3"} {
		e.ws.AddConversation(fakeslack.SimConversation{ID: id, Kind: "im", Peer: "U" + id, Created: created})
		e.postSpread(id, testUser, 1500, days(6), 0)
		e.ws.Post(id, fakeslack.SimMessage{TS: e.ago(time.Duration(i+1)*time.Minute, 7), User: testUser, Text: "newest"})
	}
	c := e.bootstrapped()
	units := c.planHistory(listCoverage(t, e), nil)
	require.Equal(t, []string{"history/D1", "history/D2", "history/D3"}, unitKeys(units), "most recently active first")

	for _, want := range [][]string{
		{"history/D2", "history/D3", "history/D1"},
		{"history/D3", "history/D1", "history/D2"},
	} {
		_, err := units[0].Step(t.Context())
		require.NoError(t, err)
		units = e.bootstrapped().planHistory(listCoverage(t, e), nil)
		assert.Equal(t, want, unitKeys(units), "a new crawl continues the rotation from stored step times")
	}
}

// legacy steps conv's history pass once, then rewrites its checkpoint with
// rewrite and returns the history calls made so far.
func (e *env) legacy(conv string, rewrite func(cur cursor) cursor) int {
	e.t.Helper()
	c := e.bootstrapped()
	h := &history{c: c, conversation: conv, created: e.now.Add(-days(400)).Unix()}
	_, err := h.Step(e.t.Context())
	require.NoError(e.t, err)
	cur, err := h.loadCursor(e.t.Context())
	require.NoError(e.t, err)
	raw, err := json.Marshal(rewrite(cur))
	require.NoError(e.t, err)
	require.NoError(e.t, e.store.WriteTeam(e.t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		return tx.SetCheckpoint(conv, store.HistoryCheckpoint, string(raw))
	}))
	return len(e.historyCalls(conv))
}

func TestLegacyWindowCursorContinuesWithoutRefetching(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 1500, days(6), 0)
	var floor string
	before := e.legacy("C1", func(cur cursor) cursor {
		floor = cur.Floor
		return cursor{Pass: passWindow, Top: cur.Top, Bottom: slackTS(e.now.Add(-days(30))), Floor: cur.Floor}
	})
	require.Equal(t, 999, e.messages("C1"))
	e.run(1)

	calls := e.historyCalls("C1")
	require.Len(t, calls, before+1, "one more page reads the rest")
	assert.Equal(t, floor, calls[before].Get("latest"), "the pass continues below the stored page")
	assert.Equal(t, 1500, e.messages("C1"))
	assert.True(t, e.coverage("C1").HistoryExhausted)
}

func TestLegacyPagedWindowContinuesBelowItsBottom(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 600, days(6), 0)
	bottom := slackTS(e.now.Add(-days(30)))
	before := e.legacy("C1", func(cur cursor) cursor {
		return cursor{Pass: passWindow, Top: cur.Top, Bottom: bottom, Floor: cur.Floor, Paged: true}
	})
	older := e.postSpread("C1", testUser, 300, days(50), days(40))
	e.run(1)

	calls := e.historyCalls("C1")
	require.Len(t, calls, before+1, "the window proved everything above its bottom")
	assert.Equal(t, bottom, calls[before].Get("latest"))
	assert.Equal(t, 900, e.messages("C1"))
	row := e.coverage("C1")
	assert.True(t, row.HistoryExhausted)
	assert.Equal(t, older[0], row.OldestTS)
}

func TestLegacyFullCursorContinuesWhereItStands(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", testUser, 1500, days(50), days(10))
	c := e.bootstrapped()
	h := &history{c: c, conversation: "C1", created: e.now.Add(-days(400)).Unix()}
	for range 2 { // first page, finish hydration
		_, err := h.Step(t.Context())
		require.NoError(t, err)
	}
	require.Equal(t, coverage.Stale, e.coverage("C1").State)
	cur, err := h.loadCursor(t.Context())
	require.NoError(t, err)
	raw, err := json.Marshal(cursor{Pass: passFull, Floor: cur.Floor})
	require.NoError(t, err)
	require.NoError(t, e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C1", store.HistoryCheckpoint, string(raw))
	}))
	e.run(1)

	calls := e.historyCalls("C1")
	require.Len(t, calls, 2)
	assert.Equal(t, cur.Floor, calls[1].Get("latest"))
	assert.Equal(t, 1500, e.messages("C1"))
	assert.True(t, e.coverage("C1").HistoryExhausted)
}

func TestThreadPageTakesItsConversationsTurn(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(400)).Unix()
	for _, id := range []string{"D1", "D2"} {
		e.ws.AddConversation(fakeslack.SimConversation{ID: id, Kind: "im", Peer: "U" + id, Created: created})
		e.postSpread(id, testUser, 1500, days(6), 0)
	}
	parent := e.ago(time.Minute, 7)
	e.ws.Post("D1", fakeslack.SimMessage{TS: parent, User: testUser, Text: "parent"})
	e.ws.Reply("D1", parent, fakeslack.SimMessage{TS: e.ago(30*time.Second, 8), User: testUser})
	e.run(1)

	assert.Equal(t, []string{"D1", "D2", "D1+", "D2", "D1"}, e.historyOrder(),
		"D1's thread page uses its turn; D2 pages between")
}

func TestThreadsFoundAcrossASegmentEndDrainInTheirSegment(t *testing.T) {
	e := newEnv(t)
	e.login.setHistory(authreg.History{Days: 60, AnchorAt: e.now})
	created := e.now.Add(-days(400)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U2", Created: created})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.postSpread("D1", testUser, 5, days(6), 0)
	e.postSpread("D1", testUser, 999, days(25), days(8))
	parent := e.ago(days(26), 7)
	e.ws.Post("D1", fakeslack.SimMessage{TS: parent, User: testUser, Text: "parent"})
	e.ws.Reply("D1", parent, fakeslack.SimMessage{TS: e.ago(days(26)-time.Hour, 8), User: testUser})
	e.postSpread("D1", testUser, 5, days(50), days(40))
	e.postSpread("C1", testUser, 999, days(6), 0)
	e.postSpread("C1", testUser, 999, days(25), days(8))
	e.postSpread("C1", testUser, 3, days(28), days(26))
	e.run(1)

	assert.Equal(t, []string{
		"D1",       // 7d DMs
		"C1", "C1", // 7d channels
		"D1", "D1+", // 30d DMs: the page that passes 30 days, then the 26-day thread it found
		"C1", // 30d channels
	}, e.historyOrder(), "a DM's 30-day thread drains before 30-day channel history")
	assert.True(t, e.coverage("D1").HistoryExhausted)
	assert.True(t, e.coverage("C1").HistoryExhausted)
}

func TestThreadsFoundOnTheFloorPageDrainAfterTheCap(t *testing.T) {
	e := newEnv(t)
	e.login.setHistory(authreg.History{Days: 60, AnchorAt: e.now})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U2", Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("D1", testUser, 999, days(20), 0)
	parent := e.ago(days(40), 7)
	e.ws.Post("D1", fakeslack.SimMessage{TS: parent, User: testUser, Text: "parent"})
	e.ws.Reply("D1", parent, fakeslack.SimMessage{TS: e.ago(days(40)-time.Hour, 8), User: testUser})
	e.postSpread("D1", testUser, 5, days(90), days(70))
	e.run(1)

	assert.Equal(t, []string{"D1", "D1", "D1+"}, e.historyOrder(), "the page that reaches the floor caps history; its thread still drains")
	row := e.coverage("D1")
	assert.True(t, row.HistoryCapped)
	assert.Equal(t, 1001, e.messages("D1"))
}
