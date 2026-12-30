package sync

import (
	"context"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// runAt crawls until idle with the clock at now.
func (e *env) runAt(now time.Time) {
	e.t.Helper()
	c := newCrawl(e.login, e.store, slog.New(slog.DiscardHandler), func() time.Time { return now }, 2, nil)
	runSched(e.t, c.sched, idle(c.sched))
}

func (e *env) tierChanges(conv string) int {
	return e.count("SELECT COUNT(*) FROM pending_changes WHERE conversation_id = ? AND op = 'tier'", conv)
}

func (e *env) conversation(id string) store.Conversation {
	e.t.Helper()
	conv, err := e.store.Conversation(e.t.Context(), testTeam, id)
	require.NoError(e.t, err)
	return conv
}

func TestJoinedUnjoinedChannelKeepsItsCoverage(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(200)).Unix()})
	stored := e.postSpread("C2", testUser, 60, days(100), days(1))
	e.run(2)
	before := e.coverage("C2")
	require.True(t, before.HistoryExhausted)
	require.Equal(t, stored[0], before.OldestTS)
	require.Equal(t, coverage.Stale, before.State)
	require.Equal(t, 0, e.tierChanges("C2"), "a new channel enters unjoined without a tier change")

	e.ws.SetMember("C2", true)
	e.ws.Post("C2", fakeslack.SimMessage{TS: e.ago(time.Hour, 900), User: testUser})
	calls := len(e.historyCalls("C2"))
	e.run(2)

	assert.True(t, e.conversation("C2").Joined, "the next listing observes the join")
	assert.Equal(t, 1, e.tierChanges("C2"))
	after := e.historyCalls("C2")[calls:]
	require.Len(t, after, 1, "one hydration page reaching the kept range; the rest is not fetched again")
	row := e.coverage("C2")
	assert.Equal(t, coverage.Stale, row.State)
	assert.True(t, row.HistoryExhausted)
	assert.Equal(t, stored[0], row.OldestTS, "the oldest covered ts is kept")
	assert.Equal(t, 61, e.messages("C2"))
}

func TestRejoinHydratesBeforeLeavingHydrating(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(200)).Unix()})
	e.postSpread("C2", testUser, 10, days(100), days(1))
	e.run(2)
	require.True(t, e.coverage("C2").HistoryExhausted)

	e.ws.SetMember("C2", true)
	missed := e.ago(time.Hour, 900)
	e.ws.Post("C2", fakeslack.SimMessage{TS: missed, User: testUser})
	c := e.crawl(1)
	var first *coverage.Row
	runSched(t, c.sched, func() bool {
		if row := e.coverage("C2"); first == nil && e.conversation("C2").Joined && row.State != coverage.Hydrating {
			first = &row
		}
		return first != nil && idle(c.sched)()
	})
	require.NotNil(t, first)
	assert.LessOrEqual(t, first.OldestTS, missed, "hydration ends only after reading what was posted while unjoined")
}

func TestLeftPublicChannelReturnsToRescans(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(200)).Unix()})
	e.postSpread("C1", testUser, 50, days(100), days(1))
	e.run(2)
	require.True(t, e.coverage("C1").LastRescanAt.IsZero())

	e.ws.SetMember("C1", false)
	e.ws.Post("C1", fakeslack.SimMessage{TS: e.ago(time.Hour, 900), User: testUser})
	calls := len(e.historyCalls("C1"))
	e.run(2)

	conv := e.conversation("C1")
	assert.False(t, conv.Joined)
	assert.Equal(t, store.TierUnjoined, conv.Tier())
	assert.Equal(t, 2, e.tierChanges("C1"), "the first listing's join, then the leave")
	after := e.historyCalls("C1")[calls:]
	require.Len(t, after, 1, "one rescan page")
	assert.NotEmpty(t, after[0].Get("oldest"), "a rescan is bounded below")
	row := e.coverage("C1")
	assert.Equal(t, coverage.Stale, row.State)
	assert.False(t, row.LastRescanAt.IsZero(), "the rescan time is recorded")
	assert.Equal(t, 51, e.messages("C1"), "history is kept and the new message read")
}

func TestLeftPrivateChannelFreezes(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "G1", Kind: "private", Member: true, Created: e.now.Add(-days(20)).Unix()})
	e.postSpread("G1", testUser, 20, days(10), days(1))
	e.run(2)

	e.ws.SetMember("G1", false)
	e.ws.Post("G1", fakeslack.SimMessage{TS: e.ago(time.Hour, 900), User: testUser})
	calls := len(e.historyCalls("G1"))
	e.run(2)

	conv := e.conversation("G1")
	assert.False(t, conv.Joined, "absence from the listing is a leave")
	assert.Equal(t, store.TierJoined, conv.Tier(), "a left private channel stays in default search")
	assert.Equal(t, 0, e.tierChanges("G1"))
	row := e.coverage("G1")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonLeftPrivate, row.Reason)
	assert.Len(t, e.historyCalls("G1"), calls, "nothing reads a left private channel")
	assert.Equal(t, 20, e.messages("G1"))
}

func TestRescanComesDueAfterItsPeriod(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(20)).Unix()})
	e.postSpread("C2", testUser, 5, days(10), days(1))
	e.runAt(e.now)
	first := e.coverage("C2").LastRescanAt
	require.False(t, first.IsZero())
	e.ws.Post("C2", fakeslack.SimMessage{TS: slackTS(e.now.Add(time.Hour)), User: testUser})

	calls := len(e.historyCalls("C2"))
	e.runAt(e.now.Add(23 * time.Hour))
	assert.Len(t, e.historyCalls("C2"), calls, "not due before the period")

	later := e.now.Add(25 * time.Hour)
	e.runAt(later)
	after := e.historyCalls("C2")[calls:]
	require.Len(t, after, 1)
	assert.Equal(t, slackTS(later.Add(-RescanLookback)), after[0].Get("oldest"), "a rescan re-reads the rescan lookback")
	row := e.coverage("C2")
	assert.Equal(t, later.Unix(), row.LastRescanAt.Unix())
	assert.Equal(t, slackTS(later), row.NewestTS)
	assert.Equal(t, 6, e.messages("C2"))

	e.login.rescan = 2 * time.Hour
	calls = len(e.historyCalls("C2"))
	e.runAt(later.Add(3 * time.Hour))
	assert.Len(t, e.historyCalls("C2"), calls+1, "the login's period applies")
}

func TestUnjoinedWaitsForMemberWork(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(200)).Unix()})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: e.now.Add(-days(200)).Unix()})
	e.postSpread("C1", testUser, 2500, days(100), 0)
	e.postSpread("C2", testUser, 10, days(10), 0)
	e.run(2)

	var order []string
	for _, f := range e.historyCalls("") {
		order = append(order, f.Get("channel"))
	}
	require.Contains(t, order, "C2")
	assert.Greater(t, slices.Index(order, "C2"), slices.Index(order, "C1"))
	for _, ch := range order[slices.Index(order, "C2"):] {
		assert.Equal(t, "C2", ch, "no unjoined page runs while member history is pending")
	}
}

func TestJoinPreemptsUnjoinedBetweenPages(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(200)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Kind: "channel", Created: created})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C3", Kind: "channel", Created: created})
	e.postSpread("C2", testUser, 4000, days(100), 0)
	e.postSpread("C3", testUser, 5, days(5), 0)
	e.login = newLogin(e.srv.URL, 20*time.Millisecond)
	c := e.crawl(2)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- c.run(ctx) }()
	require.Eventually(t, func() bool { return e.messages("C2") >= 999 }, 10*time.Second, time.Millisecond)
	require.NoError(t, e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("C3", true)
		return err
	}))
	require.Eventually(t, idle(c.sched), 30*time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	var order []string
	for _, f := range e.historyCalls("") {
		order = append(order, f.Get("channel"))
	}
	firstC3 := slices.Index(order, "C3")
	lastC2 := -1
	for i, ch := range order {
		if ch == "C2" {
			lastC2 = i
		}
	}
	require.GreaterOrEqual(t, firstC3, 0)
	assert.Less(t, firstC3, lastC2, "the joined channel's window runs before the unjoined crawl ends")
	assert.Equal(t, 4000, e.messages("C2"))
}

func TestUnreadableUnjoinedChannelFreezesAsNotMember(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C4", Kind: "channel", MembersOnly: true, Created: e.now.Add(-days(20)).Unix()})
	e.postSpread("C4", testUser, 5, days(10), days(1))
	e.run(2)

	row := e.coverage("C4")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonNotMember, row.Reason)
	assert.Len(t, e.historyCalls("C4"), 1, "the refusal is not retried")
	assert.Equal(t, 0, e.messages("C4"))

	e.ws.SetMember("C4", true)
	e.run(2)
	row = e.coverage("C4")
	assert.Equal(t, coverage.Stale, row.State, "a join makes it readable")
	assert.Empty(t, row.Reason)
	assert.Equal(t, 5, e.messages("C4"))
}

func TestDeletedUnjoinedChannelFreezesAndKeepsItsHistory(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C6", Kind: "channel", Created: e.now.Add(-days(20)).Unix()})
	e.postSpread("C6", testUser, 5, days(10), days(1))
	e.run(2)
	require.Equal(t, 5, e.messages("C6"))

	e.ws.RemoveConversation("C6")
	e.login.rescan = time.Nanosecond
	before := len(e.historyCalls("C6"))
	e.run(2)

	row := e.coverage("C6")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonNotFound, row.Reason)
	assert.Len(t, e.historyCalls("C6")[before:], 1, "the rescan freezes on the first channel_not_found")
	assert.Equal(t, 5, e.messages("C6"), "stored history stays")

	e.ws.AddConversation(fakeslack.SimConversation{ID: "C6", Kind: "channel", Created: e.now.Add(-days(20)).Unix()})
	e.login.rescan = time.Hour
	e.run(2)
	row = e.coverage("C6")
	assert.Equal(t, coverage.Stale, row.State, "listed again, it is readable again")
	assert.Empty(t, row.Reason)
}

func TestMembershipFlipDropsAStepsWrites(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(200)).Unix()})
	e.postSpread("C1", testUser, 1500, days(29), 0)
	c := e.crawl(1)
	b := &bootstrap{c: c}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	h := &history{c: c, conversation: "C1"}
	_, err := h.Step(t.Context())
	require.NoError(t, err)

	rejoin(t, e.store, "C1")
	err = h.commit(t.Context(), &cursor{Pass: passWindow}, func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C1", "probe", "x")
	})
	require.ErrorIs(t, err, errMoved)
	_, ok, err := e.store.Checkpoint(t.Context(), testTeam, "C1", "probe")
	require.NoError(t, err)
	assert.False(t, ok, "nothing the step wrote commits")
	_, ok, err = e.store.Checkpoint(t.Context(), testTeam, "C1", store.HistoryCheckpoint)
	require.NoError(t, err)
	assert.False(t, ok, "the flip deleted the pass position")
}

func TestFlipFencesStepsWithoutAHistoryCheckpoint(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "G1", Kind: "private", Member: true, Created: e.now.Add(-days(200)).Unix()})
	parent := e.ago(days(2), 1)
	e.ws.Post("G1", fakeslack.SimMessage{TS: parent, User: testUser})
	e.ws.Reply("G1", parent, fakeslack.SimMessage{TS: e.ago(days(1), 2), User: testUser})
	c := e.crawl(1)
	b := &bootstrap{c: c}
	for done := false; !done; {
		var err error
		done, err = b.Step(t.Context())
		require.NoError(t, err)
	}
	_, ok, err := e.store.Checkpoint(t.Context(), testTeam, "G1", store.HistoryCheckpoint)
	require.NoError(t, err)
	require.False(t, ok, "no pass has started")

	h := &history{c: c, conversation: "G1"}
	require.NoError(t, c.write(t.Context(), func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("G1", false)
		return err
	}))
	require.ErrorIs(t, h.commit(t.Context(), nil, func(tx *store.TeamTx) error {
		return coverage.BeginPass(t.Context(), tx.SQL(), testTeam, "G1", e.ago(0, 0), tx.Now())
	}), errMoved, "a step read before the leave cannot commit")
	row := e.coverage("G1")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonLeftPrivate, row.Reason)

	h.thread = &threadFetch{target: store.ThreadTarget{TS: parent, LatestReply: e.ago(days(1), 2)}}
	done, err := h.Step(t.Context())
	require.NoError(t, err, "a thread in progress across a flip is dropped, not failed")
	assert.False(t, done)
	assert.Nil(t, h.thread)
	assert.Equal(t, 0, e.messages("G1"), "the thread page fetched before the flip is not written")
}

func TestRestartedThreadRefusalFreezesOnce(t *testing.T) {
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C5", Kind: "channel", Created: e.now.Add(-days(20)).Unix()})
	parent := e.ago(days(2), 1)
	e.ws.Post("C5", fakeslack.SimMessage{TS: parent, User: testUser})
	e.ws.Reply("C5", parent, fakeslack.SimMessage{TS: e.ago(days(1), 2), User: testUser})
	e.run(2)
	require.Equal(t, coverage.Stale, e.coverage("C5").State)
	_, ok, err := e.store.Checkpoint(t.Context(), testTeam, "C5", store.HistoryCheckpoint)
	require.NoError(t, err)
	require.True(t, ok, "the unjoined pass left its checkpoint")

	require.NoError(t, e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
		return tx.SetCheckpoint("C5", store.RepliesCheckpoint(parent), "0")
	}))
	e.ws.SetMembersOnly("C5", true)
	e.login.rescan = time.Nanosecond
	before := len(e.srv.RequestsFor("conversations.replies"))
	e.run(2)

	row := e.coverage("C5")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonNotMember, row.Reason)
	assert.Len(t, e.srv.RequestsFor("conversations.replies")[before:], 1, "the refusal freezes on the first try")
}
