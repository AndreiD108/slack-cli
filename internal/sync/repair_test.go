package sync

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/internal/sync/live"
)

// noSearch and noThreadsView make a leg find nothing, so a test isolates
// the other.
func (e *env) noSearch() {
	e.srv.Reply("search.messages", []byte(`{"ok":true,"messages":{"total":0,"matches":[],"paging":{"page":1,"pages":1}}}`))
}

func (e *env) noThreadsView() {
	e.srv.Reply("subscriptions.thread.getView", []byte(`{"ok":true,"threads":[],"has_more":false}`))
}

func (e *env) repairCursor(conv string) repairCursor {
	e.t.Helper()
	raw, ok, err := e.store.Checkpoint(e.t.Context(), testTeam, conv, RepairCheckpoint)
	require.NoError(e.t, err)
	require.True(e.t, ok, "no repair checkpoint for %s", conv)
	var cur repairCursor
	require.NoError(e.t, json.Unmarshal([]byte(raw), &cur))
	return cur
}

func (e *env) unrepaired() (coverage.Outage, bool) {
	e.t.Helper()
	o, ok, err := coverage.UnrepairedOutage(e.t.Context(), e.store.Reader(), testTeam)
	require.NoError(e.t, err)
	return o, ok
}

func (e *env) calls(method string) int { return len(e.srv.RequestsFor(method)) }

// threadViews counts the repair's thread view pages; the read-marker
// refresh pages the view without a limit.
func (e *env) threadViews() int {
	n := 0
	for _, r := range e.srv.RequestsFor("subscriptions.thread.getView") {
		if r.Form.Get("limit") != "" {
			n++
		}
	}
	return n
}

// outageOn opens and closes a disconnect gap on conv as a reconciliation
// would, and returns its id.
func (e *env) outageOn(conv, from string, at time.Time) int64 {
	var id int64
	e.write(func(tx *store.TeamTx) error {
		var err error
		id, err = coverage.OpenGap(tx.Context(), tx.SQL(), testTeam, conv, coverage.ReasonDisconnect, from, at)
		if err != nil {
			return err
		}
		return coverage.Reconciled(tx.Context(), tx.SQL(), testTeam, conv, id, at.Add(time.Second))
	})
	return id
}

func TestRepairRecoversChangesOlderThanTheGap(t *testing.T) {
	e, msgs, replies := hydrated(t)
	e.srv.ServePersonal(e.ws)
	e.openGap("C1", msgs[5], time.Now())
	during := fmt.Sprintf("%d.000009", time.Now().Unix()-1)
	e.ws.Edit("C1", msgs[4], "edited before the gap", during)
	e.ws.Delete("C1", msgs[2])
	e.ws.React("C1", msgs[3], "eyes", "U1")
	e.ws.Delete("C1", replies[0])
	r3 := e.ago(time.Hour-3*time.Minute, 3)
	e.ws.Reply("C1", msgs[3], fakeslack.SimMessage{TS: r3, User: "U1", Text: "r3"})

	e.liveRun()

	assert.Equal(t, "edited before the gap", e.message("C1", msgs[4]).Text, "an edit older than the gap is re-read")
	assert.True(t, e.message("C1", msgs[2]).Deleted, "a delete older than the gap is tombstoned")
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM reactions WHERE conversation_id = 'C1' AND ts = ?", msgs[3]), "a reaction older than the gap is stored")
	assert.True(t, e.message("C1", replies[0]).Deleted, "a reply deleted under an old parent")
	assert.Equal(t, "r3", e.message("C1", r3).Text, "a reply added under an old parent is fetched")
	assert.Equal(t, 2, e.message("C1", msgs[3]).ReplyCount)

	_, owed := e.unrepaired()
	assert.False(t, owed, "the outage is repaired")
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM gaps WHERE scope = 'C1' AND repaired_at IS NOT NULL"))
	cur := e.repairCursor("C1")
	assert.True(t, cur.Done)
	assert.Equal(t, msgs[5], cur.Top, "up to where the reconciliation began")
	assert.Equal(t, slackTS(repairWindow(time.Unix(tsSeconds(msgs[5]), 0))), cur.Bottom, "back to the window before the last message seen")
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
	assert.Equal(t, 1, e.threadViews(), "the thread view leg ran once")
	assert.Equal(t, 1, e.calls("search.messages"), "the search leg ran once")
}

func TestRepairRunsOnlyWhenOwed(t *testing.T) {
	e, _, _ := hydrated(t)
	e.liveRun()
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
	assert.Zero(t, e.calls("search.messages"), "no outage, no repair")
	assert.Zero(t, e.threadViews())
	_, _, err := e.store.Checkpoint(t.Context(), testTeam, "C1", RepairCheckpoint)
	require.NoError(t, err)
}

func TestPlanRepairWaitsForOpenDisconnectGaps(t *testing.T) {
	e, msgs, _ := hydrated(t)
	c := e.crawl(2)
	rows := []coverage.Listed{{Row: coverage.Row{ConversationID: "C1"}, Joined: true}}
	units, err := c.planRepair(t.Context(), rows, nil)
	require.NoError(t, err)
	assert.Empty(t, units, "nothing owed")

	e.outageOn("C1", msgs[5], time.Now())
	units, err = c.planRepair(t.Context(), rows, nil)
	require.NoError(t, err)
	require.Len(t, units, 1)
	assert.Equal(t, "repair", units[0].Key())
	assert.Equal(t, ClassRepair, units[0].Class())

	open := map[string][]coverage.KnownGap{"C1": {{Reason: coverage.ReasonDisconnect}}}
	units, err = c.planRepair(t.Context(), rows, open)
	require.NoError(t, err)
	assert.Empty(t, units, "an open disconnect gap is reconciled first")
	open["C1"][0].Reason = coverage.ReasonApplyFailed
	units, err = c.planRepair(t.Context(), rows, open)
	require.NoError(t, err)
	assert.Len(t, units, 1, "other gap reasons do not hold the repair")
}

func TestPlanRepairDoesNotWaitForUnjoinedGaps(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.outageOn("C1", msgs[5], time.Now())
	c := e.crawl(2)
	rows := []coverage.Listed{
		{Row: coverage.Row{ConversationID: "C1"}, Joined: true},
		{Row: coverage.Row{ConversationID: "C2"}, Joined: false, Archived: true},
	}
	open := map[string][]coverage.KnownGap{"C2": {{Reason: coverage.ReasonDisconnect}}}
	units, err := c.planRepair(t.Context(), rows, open)
	require.NoError(t, err)
	require.Len(t, units, 1)
	assert.Equal(t, "repair", units[0].Key())
	require.Len(t, open["C2"], 1, "the unresolved gap remains recorded")

	rows[1].Joined = true
	rows[1].Archived = false
	units, err = c.planRepair(t.Context(), rows, open)
	require.NoError(t, err)
	assert.Empty(t, units, "rejoining requires reconciliation before repair")
}

func TestRepairResumesFromTheConversationCursor(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.noSearch()
	e.noThreadsView()
	id := e.outageOn("C1", msgs[5], time.Now())
	top := slackTS(time.Now())
	seed := func(cur repairCursor) {
		raw, err := json.Marshal(cur)
		require.NoError(t, err)
		e.write(func(tx *store.TeamTx) error { return tx.SetCheckpoint("C1", RepairCheckpoint, string(raw)) })
	}

	seed(repairCursor{Fence: id, Top: top, Bottom: msgs[0], Started: time.Now().UnixMilli(), Done: true})
	before := e.calls("conversations.history")
	e.liveRun()
	assert.Equal(t, before, e.calls("conversations.history"), "a conversation re-read for this outage is skipped")
	_, owed := e.unrepaired()
	assert.False(t, owed)

	id = e.outageOn("C1", msgs[5], time.Now())
	seed(repairCursor{Fence: id, Top: top, Bottom: msgs[0], Started: time.Now().UnixMilli(), Floor: msgs[3]})
	e.liveRun()
	calls := e.historyCalls("C1")[before:]
	require.Len(t, calls, 1, "one page resumes the re-read")
	assert.Equal(t, msgs[3], calls[0].Get("latest"), "from the stored floor")
	assert.Equal(t, msgs[0], calls[0].Get("oldest"), "down to the stored bottom")
	assert.Equal(t, "true", calls[0].Get("inclusive"))
	cur := e.repairCursor("C1")
	assert.True(t, cur.Done)
	assert.Equal(t, id, cur.Fence)
}

func TestRepairExtendsToALaterOutage(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.noSearch()
	e.noThreadsView()
	first := e.outageOn("C1", msgs[5], time.Now())
	e.liveRun()
	assert.Equal(t, first, e.repairCursor("C1").Fence)
	calls := e.calls("conversations.history")

	e.openGap("C1", msgs[5], time.Now())
	e.liveRun()
	cur := e.repairCursor("C1")
	assert.Greater(t, cur.Fence, first, "the later outage gets its own re-read")
	assert.True(t, cur.Done)
	assert.Greater(t, e.calls("conversations.history"), calls)
	_, owed := e.unrepaired()
	assert.False(t, owed)
}

func TestRepairThreadViewRaisesOldThread(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(40)).Unix()})
	parent := e.ago(days(20), 1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: "U1", Text: "old parent"})
	r1 := e.ago(days(19), 2)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: r1, User: "U1", Text: "r1"})
	e.ws.SubscribeThread("C1", parent, r1)
	e.srv.ServePersonal(e.ws)
	e.run(2)
	require.Equal(t, 1, e.message("C1", parent).ReplyCount)
	e.noSearch()

	e.outageOn("C1", e.ago(time.Hour, 5), time.Now())
	r2 := fmt.Sprintf("%d.000002", time.Now().Unix()-1)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: r2, User: "U1", Text: "r2 during the outage"})
	e.liveRun()

	assert.Equal(t, "r2 during the outage", e.message("C1", r2).Text, "the thread view raised the thread and the drain fetched it")
	assert.Equal(t, 2, e.message("C1", parent).ReplyCount)
	assert.Equal(t, 1, e.threadViews(), "one page: the single thread ends the leg")
}

func TestRepairSearchRaisesOldThread(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(40)).Unix()})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(40)).Unix()})
	parent, other := e.ago(days(20), 1), e.ago(days(20), 3)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: "U1", Text: "old parent"})
	e.ws.Post("C2", fakeslack.SimMessage{TS: other, User: "U1", Text: "unjoined parent"})
	e.run(2)
	e.noThreadsView()

	e.outageOn("C1", e.ago(time.Hour, 5), time.Now())
	r2 := fmt.Sprintf("%d.000002", time.Now().Unix()-1)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: r2, User: "U1", Text: "found by search"})
	e.ws.Reply("C2", other, fakeslack.SimMessage{TS: fmt.Sprintf("%d.000004", time.Now().Unix()-1), User: "U1", Text: "not ours"})
	e.liveRun()

	assert.Equal(t, "found by search", e.message("C1", r2).Text)
	assert.Equal(t, 1, e.message("C1", parent).ReplyCount)
	assert.Equal(t, 0, e.message("C2", other).ReplyCount, "a reply in a conversation the login is not in is left to its rescan")
	searches := e.srv.RequestsFor("search.messages")
	require.Len(t, searches, 1)
	day := time.Unix(time.Now().Unix(), 0).UTC().Add(-time.Hour - 24*time.Hour).Format(time.DateOnly)
	assert.Equal(t, "after:"+day+" is:thread", searches[0].Form.Get("query"), "thread messages since the day before the outage")
	assert.Equal(t, "100", searches[0].Form.Get("count"))
}

func TestRepairableKeepsReadableMembersPastHydration(t *testing.T) {
	rows := []coverage.Listed{
		{Row: coverage.Row{ConversationID: "member", State: coverage.Current}, Joined: true},
		{Row: coverage.Row{ConversationID: "stale", State: coverage.Stale}, Joined: true},
		{Row: coverage.Row{ConversationID: "plan_limit", State: coverage.Partial, Reason: coverage.ReasonPlanLimit}, Joined: true},
		{Row: coverage.Row{ConversationID: "hydrating", State: coverage.Hydrating}, Joined: true},
		{Row: coverage.Row{ConversationID: "left", State: coverage.Partial, Reason: coverage.ReasonLeftPrivate}, Joined: false},
		{Row: coverage.Row{ConversationID: "not_member", State: coverage.Partial, Reason: coverage.ReasonNotMember}, Joined: true},
		{Row: coverage.Row{ConversationID: "not_found", State: coverage.Partial, Reason: coverage.ReasonNotFound}, Joined: true},
		{Row: coverage.Row{ConversationID: "unjoined", State: coverage.Stale}, Joined: false, Kind: "channel"},
		{Row: coverage.Row{ConversationID: "archived", State: coverage.Current}, Joined: true, Archived: true},
	}
	var ids []string
	for _, r := range repairable(rows) {
		ids = append(ids, r.ConversationID)
	}
	assert.Equal(t, []string{"member", "stale", "plan_limit"}, ids)
}

func TestRepairFreezesAConversationSlackNoLongerHas(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.noSearch()
	e.noThreadsView()
	e.outageOn("C1", msgs[5], time.Now())
	stored := e.messages("C1")
	e.ws.RemoveConversation("C1")

	r := &repair{c: e.crawl(1)}
	for done, n := false, 0; !done; n++ {
		require.Less(t, n, 100, "the repair finishes")
		var err error
		done, err = r.Step(t.Context())
		require.NoError(t, err)
	}
	row := e.coverage("C1")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonNotFound, row.Reason)
	_, owed := e.unrepaired()
	assert.False(t, owed)
	assert.Equal(t, stored, e.messages("C1"), "stored history stays")
}

func TestRepairSkipsALegSlackRefuses(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.srv.Reply("search.messages", []byte(`{"ok":false,"error":"not_allowed_token_type"}`))
	// The thread view is not served at all: unknown_method.
	e.outageOn("C1", msgs[5], time.Now())
	e.ws.Edit("C1", msgs[2], "edited", "1.1")
	e.liveRun()
	assert.Equal(t, "edited", e.message("C1", msgs[2]).Text, "the re-read runs alone")
	assert.Equal(t, 1, e.calls("search.messages"), "a refused leg is not retried")
	assert.Equal(t, 1, e.threadViews())
	_, owed := e.unrepaired()
	assert.False(t, owed)
}

// liveReply stores a reply as the feed applies one after the reconnect: the
// row is written and the parent's fetched mark moves to it.
func (e *env) liveReply(conv, parent, ts, text string) {
	e.t.Helper()
	e.ws.Reply(conv, parent, fakeslack.SimMessage{TS: ts, User: "U1", Text: text})
	e.write(func(tx *store.TeamTx) error {
		raw := fmt.Appendf(nil, `{"type":"message","ts":%q,"thread_ts":%q,"user":"U1","text":%q}`, ts, parent, text)
		var m slackapi.Message
		require.NoError(e.t, json.Unmarshal(raw, &m))
		m.Raw = raw
		if _, err := apply.WriteMessage(tx, conv, &m); err != nil {
			return err
		}
		_, err := tx.NoteReply(conv, parent, ts)
		return err
	})
}

// A reply posted during the outage, then one applied live after the
// reconnect: the live reply moved the fetched mark past the missed one, so
// only a count comparison can find it.
func TestRepairThreadViewFindsReplyBelowTheFetchedMark(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(40)).Unix()})
	parent := e.ago(days(20), 1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: "U1", Text: "old parent"})
	r1 := e.ago(days(19), 2)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: r1, User: "U1", Text: "r1"})
	e.ws.SubscribeThread("C1", parent, r1)
	e.srv.ServePersonal(e.ws)
	e.run(2)
	e.noSearch()

	e.outageOn("C1", e.ago(time.Hour, 5), time.Now())
	missed := fmt.Sprintf("%d.000002", time.Now().Unix()-2)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: missed, User: "U1", Text: "missed during the outage"})
	e.liveReply("C1", parent, fmt.Sprintf("%d.000003", time.Now().Unix()-1), "live after the reconnect")
	require.Equal(t, 2, e.message("C1", parent).ReplyCount, "the live reply counted only itself and the stored one")
	e.liveRun()

	assert.Equal(t, "missed during the outage", e.message("C1", missed).Text)
	assert.Equal(t, 3, e.message("C1", parent).ReplyCount)
}

func TestRepairSearchFindsReplyBelowTheFetchedMark(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(40)).Unix()})
	parent := e.ago(days(20), 1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: "U1", Text: "old parent"})
	e.run(2)
	e.noThreadsView()

	e.outageOn("C1", e.ago(time.Hour, 5), time.Now())
	missed := fmt.Sprintf("%d.000002", time.Now().Unix()-2)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: missed, User: "U1", Text: "missed during the outage"})
	e.liveReply("C1", parent, fmt.Sprintf("%d.000003", time.Now().Unix()-1), "live after the reconnect")
	e.liveRun()

	assert.Equal(t, "missed during the outage", e.message("C1", missed).Text)
	assert.Equal(t, 2, e.message("C1", parent).ReplyCount)
}

// A reply edited during the outage leaves its parent's count and latest
// reply unchanged: the re-read fetches every thread in its window anyway.
func TestRepairRefetchesEveryThreadInTheWindow(t *testing.T) {
	e, msgs, replies := hydrated(t)
	e.noSearch()
	e.noThreadsView()
	e.outageOn("C1", msgs[5], time.Now())
	e.ws.Edit("C1", replies[0], "reply edited during the outage", "1.1")
	e.ws.React("C1", replies[1], "eyes", "U1")
	e.liveRun()

	assert.Equal(t, "reply edited during the outage", e.message("C1", replies[0]).Text)
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM reactions WHERE conversation_id = 'C1' AND ts = ?", replies[1]))
	assert.Equal(t, 2, e.message("C1", msgs[3]).ReplyCount)
}

func TestRepairWindowCountsWeekdaysOnly(t *testing.T) {
	zone := time.FixedZone("EEST", 3*3600)
	day := func(d, hour int) time.Time { return time.Date(2026, 10, d, hour, 0, 0, 0, zone) }
	for _, tc := range []struct {
		name       string
		seen, want time.Time
	}{
		{"monday reaches back over the weekend", day(12, 15), day(8, 0)},
		{"tuesday", day(13, 9), day(9, 0)},
		{"wednesday", day(14, 23), day(12, 0)},
		{"saturday", day(17, 12), day(15, 0)},
		{"sunday", day(18, 12), day(15, 0)},
		{"local day, not UTC", day(12, 1), day(8, 0)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, repairWindow(tc.seen.UTC().In(zone)))
		})
	}
}

func TestOutageAnchorsOnTheFirstDisconnect(t *testing.T) {
	e := newEnv(t)
	first := time.Now().Add(-time.Hour)
	e.outageOn("C1", "1700000100.000000", first)
	e.outageOn("C2", "1700000200.000000", first)
	e.outageOn("C1", "1700000300.000000", first.Add(time.Minute))
	o, ok := e.unrepaired()
	require.True(t, ok)
	assert.Equal(t, "1700000200.000000", o.Seen, "the newest point seen before the first outage")
	assert.Equal(t, "1700000100.000000", o.From)
}

// A reconciliation moves a quiet conversation's live checkpoint to its own
// start, so the next outage's gap starts recent though nothing was posted.
func TestRepairSkipsConversationsWithNothingStoredInTheWindow(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(5)).Unix()})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Member: true, Created: e.now.Add(-days(30)).Unix()})
	e.postSpread("C1", "U1", 3, days(1), time.Hour)
	e.postSpread("C2", "U1", 3, days(20), days(10))
	e.run(2)
	e.noSearch()
	e.noThreadsView()
	disconnect := func() {
		_, err := live.OpenDisconnectGaps(t.Context(), e.store, e.login.Scope())
		require.NoError(t, err)
	}
	repaired := func(conv string) bool {
		_, ok, err := e.store.Checkpoint(t.Context(), testTeam, conv, RepairCheckpoint)
		require.NoError(t, err)
		return ok
	}

	disconnect()
	e.liveRun()
	require.True(t, e.repairCursor("C1").Done)
	assert.False(t, repaired("C2"), "nothing stored in the window")

	disconnect()
	gaps, err := coverage.OpenGaps(t.Context(), e.store.Reader(), testTeam)
	require.NoError(t, err)
	e.write(func(tx *store.TeamTx) error {
		for conv, open := range gaps {
			if err := coverage.Reconciled(tx.Context(), tx.SQL(), testTeam, conv, open[len(open)-1].ID, time.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	rows, err := coverage.List(t.Context(), e.store.Reader(), testTeam)
	require.NoError(t, err)
	p, err := repairProgress(t.Context(), e.store, testTeam, rows, authreg.History{}, time.Local)
	require.NoError(t, err)
	assert.Equal(t, wire.SyncProgress{Remaining: 1}, *p, "only the active conversation is owed a re-read")
	e.liveRun()
	assert.False(t, repaired("C2"), "its gap now starts at the last reconciliation, still nothing stored")
	_, owed := e.unrepaired()
	assert.False(t, owed)
}
