package sync

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestBootstrapRecordsMembershipThroughCoverage(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(10)).Unix()
	e.ws.AddUser("U2")
	for _, c := range []fakeslack.SimConversation{
		{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: created},
		{ID: "C2", Name: "elsewhere", Kind: "channel", Created: created},
		{ID: "G1", Name: "secret", Kind: "private", Member: true, Created: created},
		{ID: "D1", Kind: "im", Peer: "U2", Created: created},
		{ID: "M1", Name: "mpdm-a--b", Kind: "mpim", Created: created},
	} {
		e.ws.AddConversation(c)
	}
	e.run(2)

	for id, joined := range map[string]bool{"C1": true, "C2": false, "G1": true, "D1": true, "M1": true} {
		conv, err := e.store.Conversation(t.Context(), testTeam, id)
		require.NoError(t, err)
		assert.Equal(t, joined, conv.Joined, id)
		row := e.coverage(id)
		assert.Equal(t, coverage.Stale, row.State, id)
		assert.True(t, row.HistoryExhausted, "%s: every readable conversation is read back to its start", id)
	}
	c2, err := e.store.Conversation(t.Context(), testTeam, "C2")
	require.NoError(t, err)
	assert.Equal(t, "topic of elsewhere", c2.Topic, "unjoined channels keep their metadata")
	require.Len(t, e.historyCalls("C2"), 1, "unjoined history is read once, from now")
	assert.Empty(t, e.historyCalls("C2")[0].Get("oldest"))
	assert.False(t, e.coverage("C2").LastRescanAt.IsZero())
	assert.Equal(t, 2, e.count("SELECT COUNT(*) FROM conversation_members WHERE conversation_id = 'D1'"))
	assert.Equal(t, 2, e.count("SELECT COUNT(*) FROM users"))
}

func TestBootstrapRefusesAnotherIdentity(t *testing.T) {
	e := newEnv(t)
	e.ws.UserID = "U0OTHER"
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true})
	c := e.crawl(1)
	runSched(t, c.sched, func() bool { return c.sched.Snapshot().LastError != nil })
	assert.Equal(t, "bootstrap", c.sched.Snapshot().LastError.Unit)
	assert.Contains(t, c.sched.Snapshot().LastError.Message, "U0OTHER")
	assert.Empty(t, e.srv.RequestsFor("conversations.list"))
}

func TestHistoryPagesWindowThenFull(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(200)).Unix()})
	recent := e.postSpread("C1", testUser, 1100, days(29), 0)
	old := e.postSpread("C1", testUser, 300, days(200), days(31))
	e.run(2)

	assert.Equal(t, 1400, e.messages("C1"))
	row := e.coverage("C1")
	assert.Equal(t, coverage.Stale, row.State)
	assert.True(t, row.HistoryExhausted)
	assert.Empty(t, row.Reason)
	assert.Equal(t, old[0], row.OldestTS)

	calls := e.historyCalls("C1")
	require.Len(t, calls, 3)
	bottom := calls[0].Get("oldest")
	assert.NotEmpty(t, bottom, "the window pass is bounded below")
	assert.Empty(t, calls[0].Get("latest"), "the window starts at now")
	assert.Equal(t, "999", calls[0].Get("limit"))
	assert.Equal(t, bottom, calls[1].Get("oldest"))
	assert.Equal(t, recent[1100-999], calls[1].Get("latest"), "the second page continues below the first page's oldest")
	assert.Equal(t, bottom, calls[2].Get("latest"), "the full pass starts at the window's bottom")
	assert.Equal(t, "true", calls[2].Get("inclusive"))
	assert.Empty(t, calls[2].Get("oldest"))
}

func TestWindowsRunBeforeFullHistoryMostRecentFirst(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(200)).Unix()
	for _, id := range []string{"CA", "CB"} {
		e.ws.AddConversation(fakeslack.SimConversation{ID: id, Kind: "channel", Member: true, Created: created})
		e.ws.Post(id, fakeslack.SimMessage{TS: e.ago(days(60), 1), User: testUser})
	}
	e.ws.Post("CB", fakeslack.SimMessage{TS: e.ago(days(5), 2), User: testUser})
	e.ws.Post("CA", fakeslack.SimMessage{TS: e.ago(time.Hour, 3), User: testUser})
	e.run(1)

	var order []string
	for _, f := range e.historyCalls("") {
		pass := "full"
		if f.Get("oldest") != "" {
			pass = "window"
		}
		order = append(order, f.Get("channel")+"/"+pass)
	}
	assert.Equal(t, []string{"CA/window", "CB/window", "CA/full", "CB/full"}, order)
}

func TestHistoryResumesFromCheckpoint(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(200)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: created})
	e.postSpread("C1", testUser, 1500, days(29), 0)

	first := e.crawl(1)
	b := &bootstrap{c: first}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	h := &history{c: first, conversation: "C1", created: created, class: ClassWindow}
	done, err := h.Step(t.Context())
	require.NoError(t, err)
	require.False(t, done)
	require.Equal(t, 999, e.messages("C1"))
	raw, ok, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.HistoryCheckpoint)
	require.NoError(t, err)
	require.True(t, ok)
	var saved cursor
	require.NoError(t, json.Unmarshal([]byte(raw), &saved))
	require.NotEmpty(t, saved.Floor)

	e.run(2)
	calls := e.historyCalls("C1")
	require.GreaterOrEqual(t, len(calls), 2)
	assert.Equal(t, saved.Floor, calls[1].Get("latest"), "the restart continues below the committed page")
	assert.Equal(t, saved.Bottom, calls[1].Get("oldest"), "the window keeps its original bottom")
	assert.Equal(t, 1500, e.messages("C1"))
	assert.Equal(t, coverage.Stale, e.coverage("C1").State)
}

func TestThreadsFetchAgainWhenRepliesAreNewer(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(5)).Unix()})
	parent := e.ago(days(2), 1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: parent, User: testUser, Text: "parent"})
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: e.ago(days(2)-time.Hour, 2), User: testUser})
	firstLatest := e.ago(days(2)-2*time.Hour, 3)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: firstLatest, User: testUser})
	e.run(2)

	assert.Equal(t, 3, e.messages("C1"))
	fetched, ok, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(parent))
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, firstLatest, fetched)
	require.Len(t, e.srv.RequestsFor("conversations.replies"), 1)
	assert.Empty(t, e.srv.RequestsFor("conversations.replies")[0].Form.Get("oldest"))

	newest := e.ago(days(1), 4)
	e.ws.Reply("C1", parent, fakeslack.SimMessage{TS: newest, User: testUser})
	e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(days(1), 5), User: testUser, Text: "unthreaded"})
	rejoin(t, e.store, "C1")
	e.run(2)

	replies := e.srv.RequestsFor("conversations.replies")
	require.Len(t, replies, 2, "the thread is fetched again only because its latest_reply moved")
	assert.Equal(t, firstLatest, replies[1].Form.Get("oldest"))
	assert.Equal(t, 5, e.messages("C1"))
	fetched, _, err = e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(parent))
	require.NoError(t, err)
	assert.Equal(t, newest, fetched)
}

// rejoin leaves and joins conv, so its window pass runs again.
func rejoin(t *testing.T, st *store.Store, conv string) {
	t.Helper()
	require.NoError(t, st.WriteTeam(t.Context(), store.Scope{TeamID: testTeam, Generation: 1}, func(tx *store.TeamTx) error {
		if _, err := tx.SetMembership(conv, false); err != nil {
			return err
		}
		_, err := tx.SetMembership(conv, true)
		return err
	}))
}

func TestExhaustedHistoryUnderPlanLimitIsPartial(t *testing.T) {
	for _, tc := range []struct {
		plan  string
		state coverage.State
	}{
		{plan: "free", state: coverage.Partial},
		{plan: "", state: coverage.Partial},
		{plan: "std", state: coverage.Stale},
	} {
		t.Run("plan="+tc.plan, func(t *testing.T) {
			e := newEnv(t)
			e.ws.Plan = tc.plan
			e.ws.AddConversation(fakeslack.SimConversation{
				ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(200)).Unix(),
				HiddenBefore: e.ago(days(90), 0),
			})
			e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(days(120), 1), User: testUser})
			e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(days(60), 2), User: testUser})
			e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(days(10), 3), User: testUser})
			e.run(2)

			row := e.coverage("C1")
			assert.Equal(t, tc.state, row.State)
			assert.True(t, row.HistoryExhausted)
			if tc.state == coverage.Partial {
				assert.Equal(t, coverage.ReasonPlanLimit, row.Reason)
			} else {
				assert.Empty(t, row.Reason)
			}
			assert.Equal(t, 2, e.messages("C1"))
			assert.Equal(t, e.ago(days(60), 2), row.OldestTS)
		})
	}
}

func TestMissingAuthorsResolvedOnce(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	e.ws.AddUnlistedUser("U9")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(5)).Unix()})
	for i, u := range []string{"U2", "U9", "U404", "U9", "B0BOT"} {
		e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(days(1), i), User: u})
	}
	e.run(2)

	asked := map[string]int{}
	for _, r := range e.srv.RequestsFor("users.info") {
		asked[r.Form.Get("user")]++
	}
	assert.Equal(t, map[string]int{"U9": 1, "U404": 1}, asked)
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM users WHERE id = 'U9'"))
	assert.Equal(t, 0, e.count("SELECT COUNT(*) FROM users WHERE id = 'U404'"))
}

func TestTiersCountMemberStagesAndPartial(t *testing.T) {
	row := func(kind string, joined bool, state coverage.State, exhausted bool, oldest, reason string) coverage.Listed {
		return coverage.Listed{
			Row:  coverage.Row{State: state, HistoryExhausted: exhausted, OldestTS: oldest, Reason: reason},
			Kind: kind, Joined: joined,
		}
	}
	tiers, oldest := tiers([]coverage.Listed{
		row("channel", true, coverage.Hydrating, false, "", ""),
		row("dm", true, coverage.Stale, false, "1700000300.000000", ""),
		row("private", true, coverage.Stale, true, "1700000100.000000", ""),
		row("channel", true, coverage.Partial, true, "1700000200.000000", coverage.ReasonPlanLimit),
		row("channel", false, coverage.Stale, false, "", ""),
		row("channel", false, coverage.Partial, false, "", coverage.ReasonNotMember),
		row("private", false, coverage.Partial, false, "", "left_private"),
	})
	assert.Equal(t, 1, tiers.Window.Remaining)
	assert.Equal(t, 3, tiers.Window.Done)
	assert.Equal(t, 2, tiers.Full.Remaining)
	assert.Equal(t, 2, tiers.Full.Done)
	assert.Equal(t, wire.SyncUnjoined{History: wire.SyncProgress{Remaining: 1}, NotMember: 1}, tiers.Unjoined)
	assert.Equal(t, map[string]int{coverage.ReasonPlanLimit: 1, "left_private": 1}, tiers.Partial)
	assert.Equal(t, "1700000100.000000", oldest)
}
