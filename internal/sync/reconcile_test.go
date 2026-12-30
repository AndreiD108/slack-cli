package sync

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// hydrated is an env whose C1 holds msgs (oldest first) and is stale after a
// finished crawl; msgs[3] is a thread parent with replies r1 and r2.
func hydrated(t *testing.T) (*env, []string, [2]string) {
	t.Helper()
	e := newEnv(t)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Kind: "channel", Member: true, Created: e.now.Add(-days(5)).Unix()})
	msgs := e.postSpread("C1", "U1", 6, days(3), time.Hour)
	replies := [2]string{e.ago(time.Hour-time.Minute, 1), e.ago(time.Hour-2*time.Minute, 2)}
	for _, r := range replies {
		e.ws.Reply("C1", msgs[3], fakeslack.SimMessage{TS: r, User: "U1", Text: "r"})
	}
	e.run(2)
	require.Equal(t, coverage.Stale, e.coverage("C1").State)
	time.Sleep(2 * time.Millisecond) // reconciliation tombstones only rows written before it starts
	return e, msgs, replies
}

func (e *env) write(fn func(tx *store.TeamTx) error) {
	e.t.Helper()
	require.NoError(e.t, e.store.WriteTeam(e.t.Context(), e.login.Scope(), fn))
}

func (e *env) openGap(conv, from string, at time.Time) {
	e.write(func(tx *store.TeamTx) error {
		_, err := coverage.OpenGap(tx.Context(), tx.SQL(), testTeam, conv, coverage.ReasonDisconnect, from, at)
		return err
	})
}

func (e *env) message(conv, ts string) store.Message {
	e.t.Helper()
	m, err := e.store.Message(e.t.Context(), testTeam, conv, ts)
	require.NoError(e.t, err)
	return m
}

func (e *env) openGaps(conv string) []coverage.KnownGap {
	e.t.Helper()
	g, err := coverage.OpenGaps(e.t.Context(), e.store.Reader(), testTeam)
	require.NoError(e.t, err)
	return g[conv]
}

// liveRun crawls with the feed marked live until no unit is left.
func (e *env) liveRun() *crawl {
	e.t.Helper()
	c := e.crawl(2)
	c.live = true
	runSched(e.t, c.sched, idle(c.sched))
	return c
}

func TestReconcileRecoversGapAndTurnsCurrent(t *testing.T) {
	e, msgs, replies := hydrated(t)
	e.openGap("C1", msgs[1], time.Now())

	newer := fmt.Sprintf("%d.000009", time.Now().Unix()-1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: newer, User: "U1", Text: "during gap"})
	e.ws.Edit("C1", msgs[4], "edited", newer)
	e.ws.Delete("C1", msgs[2])
	e.ws.Delete("C1", msgs[0]) // older than the gap: not reconciled
	e.ws.Delete("C1", replies[0])
	r3 := e.ago(time.Hour-3*time.Minute, 3)
	e.ws.Reply("C1", msgs[3], fakeslack.SimMessage{TS: r3, User: "U1", Text: "r3"})

	e.liveRun()

	assert.Equal(t, "during gap", e.message("C1", newer).Text)
	assert.Equal(t, "edited", e.message("C1", msgs[4]).Text)
	assert.True(t, e.message("C1", msgs[2]).Deleted, "deleted in the gap's range")
	assert.True(t, e.message("C1", msgs[0]).Deleted, "older than the gap: the repair after the reconciliation re-reads it")
	assert.True(t, e.message("C1", replies[0]).Deleted, "reply gone from a changed thread")
	assert.False(t, e.message("C1", replies[1]).Deleted)
	assert.Equal(t, "r3", e.message("C1", r3).Text)

	row := e.coverage("C1")
	assert.Equal(t, coverage.Current, row.State)
	assert.Empty(t, e.openGaps("C1"))
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM gaps WHERE scope = 'C1' AND closed_at IS NOT NULL AND from_ts = ?", msgs[1]),
		"the closed gap row stays as the record of the downtime")
	assert.False(t, row.LastReconciledAt.IsZero())
	live, _, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.LiveCheckpoint)
	require.NoError(t, err)
	assert.GreaterOrEqual(t, live, newer)
}

func TestReconcileWaitsForFeed(t *testing.T) {
	e, _, _ := hydrated(t)
	e.run(2)
	assert.Equal(t, coverage.Stale, e.coverage("C1").State, "no reconciliation without a live feed")
	e.liveRun()
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
	assert.Empty(t, e.historyCalls("C1")[len(e.historyCalls("C1"))-1].Get("latest"), "reconcile pages from now")
}

func TestReconcileEmptyPaginationDeletesNothing(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.openGap("C1", msgs[5], time.Now())
	e.ws.Delete("C1", msgs[5])
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	r.c.live = true
	steps(t, r)
	assert.False(t, e.message("C1", msgs[5]).Deleted, "nothing returned, nothing deleted; the repair re-reads it")
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
}

func TestThreadTargetOnCurrentConversationIsFetched(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.liveRun()
	require.Equal(t, coverage.Current, e.coverage("C1").State)
	late := e.ago(time.Minute, 7)
	e.ws.Reply("C1", msgs[0], fakeslack.SimMessage{TS: late, User: "U1", Text: "late"})
	// As a message_replied event leaves it: the parent shows a reply not yet fetched.
	e.write(func(tx *store.TeamTx) error {
		_, err := tx.SetThreadState("C1", msgs[0], 1, late)
		return err
	})
	e.liveRun()
	assert.Equal(t, "late", e.message("C1", late).Text)
	fetched, _, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(msgs[0]))
	require.NoError(t, err)
	assert.Equal(t, late, fetched)
}

// steps drives one reconcile unit by hand until it reports done.
func steps(t *testing.T, r *reconcile) int {
	t.Helper()
	for n := 1; n < 100; n++ {
		done, err := r.Step(t.Context())
		require.NoError(t, err)
		if done {
			return n
		}
	}
	t.Fatal("reconcile did not finish")
	return 0
}

func TestGapOpenedDuringRunStaysOpenInSameMillisecond(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.openGap("C1", msgs[4], time.Now())
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	done, err := r.Step(t.Context())
	require.NoError(t, err)
	require.False(t, done)
	e.openGap("C1", msgs[5], r.run.started) // same millisecond as the run's start
	steps(t, r)

	gaps := e.openGaps("C1")
	require.Len(t, gaps, 1)
	assert.Equal(t, msgs[5], gaps[0].From)
	assert.Equal(t, coverage.Gap, e.coverage("C1").State)
}

func TestLateCommittedOlderGapGetsAnotherRun(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.openGap("C1", msgs[4], time.Now())
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	_, err := r.Step(t.Context())
	require.NoError(t, err)
	e.openGap("C1", msgs[2], r.run.started.Add(-time.Second)) // opened before the run, committed after it read gaps
	steps(t, r)
	require.Len(t, e.openGaps("C1"), 1, "a gap the run did not see stays open")

	e.liveRun()
	assert.Empty(t, e.openGaps("C1"))
	var oldest []string
	for _, call := range e.historyCalls("C1") {
		oldest = append(oldest, call.Get("oldest"))
	}
	assert.Contains(t, oldest, msgs[2], "the next run starts from the older gap")
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
}

func TestStaleReconcileStartsAtCoverageNotLiveCheckpoint(t *testing.T) {
	e, _, _ := hydrated(t)
	newest := e.coverage("C1").NewestTS
	missed := fmt.Sprintf("%d.000003", tsSeconds(newest)+1)
	e.ws.Post("C1", fakeslack.SimMessage{TS: missed, User: "U1", Text: "before the feed came up"})
	e.write(func(tx *store.TeamTx) error { // a newer live message moved the checkpoint
		return tx.SetCheckpoint("C1", store.LiveCheckpoint, fmt.Sprintf("%d.000001", time.Now().Unix()))
	})
	e.liveRun()
	assert.Equal(t, "before the feed came up", e.message("C1", missed).Text)
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
}

func TestRepeatedHistoryPageKeepsGapOpen(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.openGap("C1", msgs[1], time.Now())
	page := fmt.Sprintf(`{"ok":true,"has_more":true,"messages":[{"type":"message","ts":%q,"user":"U1","text":"m"}]}`, msgs[5])
	e.srv.Reply("conversations.history", []byte(page))
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	_, err := r.Step(t.Context())
	require.NoError(t, err)
	_, err = r.Step(t.Context())
	require.NoError(t, err, "first page moves the floor")
	_, err = r.Step(t.Context())
	require.ErrorContains(t, err, "nothing older")
	assert.False(t, r.run.paged)
	assert.Len(t, e.openGaps("C1"), 1)
	assert.Equal(t, coverage.Gap, e.coverage("C1").State)
	assert.False(t, e.message("C1", msgs[3]).Deleted, "no absence deletion from an incomplete pagination")
}

func TestRestartKeepsChangedThreadToCompare(t *testing.T) {
	e, msgs, replies := hydrated(t)
	e.openGap("C1", msgs[2], time.Now())
	e.ws.Delete("C1", replies[1]) // the latest reply: the parent's latest_reply moves back
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	for r.run == nil || !r.run.paged {
		_, err := r.Step(t.Context())
		require.NoError(t, err)
	}
	require.NotEmpty(t, r.run.threads)
	// The daemon stops here; a new unit starts over.
	steps(t, &reconcile{c: e.crawl(1), conversation: "C1"})
	assert.True(t, e.message("C1", replies[1]).Deleted)
	assert.False(t, e.message("C1", replies[0]).Deleted)
}

func TestLastReplyDeletedIsTombstonedByHistoryPage(t *testing.T) {
	e, msgs, replies := hydrated(t)
	e.openGap("C1", msgs[2], time.Now())
	e.ws.Delete("C1", replies[0])
	e.ws.Delete("C1", replies[1]) // the parent now shows no replies: it is no thread target
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	for r.run == nil || !r.run.paged {
		_, err := r.Step(t.Context())
		require.NoError(t, err)
	}
	assert.Empty(t, r.run.threads)
	assert.True(t, e.message("C1", replies[0]).Deleted, "tombstoned with the page, before any restart")
	assert.True(t, e.message("C1", replies[1]).Deleted)
	// The daemon stops here; a new unit starts over.
	steps(t, &reconcile{c: e.crawl(1), conversation: "C1"})
	assert.Equal(t, 0, e.message("C1", msgs[3]).ReplyCount)
	assert.Equal(t, coverage.Current, e.coverage("C1").State)
}

// toThreadFetch steps a reconcile of C1 until only thread fetches are left.
func toThreadFetch(t *testing.T, e *env) *reconcile {
	t.Helper()
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	for r.run == nil || !r.run.cleaned {
		_, err := r.Step(t.Context())
		require.NoError(t, err)
	}
	return r
}

func TestEmptyRepliesFetchProvesOnlyQueuedLatest(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.liveRun()
	queued := e.ago(time.Minute, 7)
	e.write(func(tx *store.TeamTx) error {
		_, err := tx.SetThreadState("C1", msgs[0], 1, queued)
		return err
	})
	e.srv.Reply("conversations.replies", []byte(`{"ok":true,"has_more":false,"messages":[]}`))
	r := toThreadFetch(t, e)
	unseen := e.ago(time.Second, 8)
	e.write(func(tx *store.TeamTx) error { // a live message_replied lands during the fetch
		_, err := tx.SetThreadState("C1", msgs[0], 2, unseen)
		return err
	})
	steps(t, r)
	fetched, _, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(msgs[0]))
	require.NoError(t, err)
	assert.Equal(t, queued, fetched, "the fetch proves the latest reply known when it was queued")
	targets, err := e.store.ThreadTargets(t.Context(), testTeam, "C1", "", 10)
	require.NoError(t, err)
	require.Len(t, targets, 1, "the reply announced during the fetch is still to fetch")
}

func TestThreadNotFoundRetiresTarget(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.liveRun()
	e.write(func(tx *store.TeamTx) error {
		_, err := tx.SetThreadState("C1", msgs[0], 1, e.ago(time.Minute, 7))
		return err
	})
	e.srv.Reply("conversations.replies", []byte(`{"ok":false,"error":"thread_not_found"}`))
	steps(t, toThreadFetch(t, e))
	targets, err := e.store.ThreadTargets(t.Context(), testTeam, "C1", "", 10)
	require.NoError(t, err)
	assert.Empty(t, targets, "a thread Slack does not hold is not retried")
}

func TestThreadNotFoundKeepsReplyAnnouncedDuringRequest(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.liveRun()
	queued := e.ago(time.Minute, 7)
	e.write(func(tx *store.TeamTx) error {
		_, err := tx.SetThreadState("C1", msgs[0], 1, queued)
		return err
	})
	newer := e.ago(time.Second, 8)
	var announced error
	e.srv.Handle("conversations.replies", func(fakeslack.Request) (int, []byte) {
		// A live message_replied commits while the request is in flight.
		announced = e.store.WriteTeam(t.Context(), e.login.Scope(), func(tx *store.TeamTx) error {
			_, err := tx.SetThreadState("C1", msgs[0], 2, newer)
			return err
		})
		return 200, []byte(`{"ok":false,"error":"thread_not_found"}`)
	})
	steps(t, toThreadFetch(t, e))
	require.NoError(t, announced)
	fetched, _, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(msgs[0]))
	require.NoError(t, err)
	assert.Equal(t, queued, fetched, "only the reply known when queued is retired")
	targets, err := e.store.ThreadTargets(t.Context(), testTeam, "C1", "", 10)
	require.NoError(t, err)
	assert.Len(t, targets, 1)
}

func TestFetchCheckpointsOnlyProvenReplies(t *testing.T) {
	e, msgs, replies := hydrated(t)
	e.openGap("C1", msgs[2], time.Now())
	r4 := e.ago(time.Hour-4*time.Minute, 4)
	e.ws.Reply("C1", msgs[3], fakeslack.SimMessage{TS: r4, User: "U1"})
	reply := func(ts string) string {
		return fmt.Sprintf(`{"type":"message","ts":%q,"thread_ts":%q,"user":"U1","text":"r"}`, ts, msgs[3])
	}
	e.srv.ReplyPages("conversations.replies", map[string][]byte{
		"": fmt.Appendf(nil, `{"ok":true,"has_more":true,"response_metadata":{"next_cursor":"c2"},"messages":[`+
			`{"type":"message","ts":%q,"thread_ts":%q,"reply_count":3,"latest_reply":%q,"user":"U1","text":"m"},%s]}`,
			msgs[3], msgs[3], r4, reply(replies[0])),
		"c2": fmt.Appendf(nil, `{"ok":true,"has_more":false,"messages":[%s,%s]}`, reply(replies[1]), reply(r4)),
	})
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	for r.run == nil || !r.run.cleaned {
		_, err := r.Step(t.Context())
		require.NoError(t, err)
	}
	_, err := r.Step(t.Context()) // first replies page, with the parent
	require.NoError(t, err)
	unseen := e.ago(time.Minute, 8)
	e.write(func(tx *store.TeamTx) error { // a live message_replied lands between the pages
		_, err := tx.SetThreadState("C1", msgs[3], 4, unseen)
		return err
	})
	steps(t, r)
	fetched, _, err := e.store.Checkpoint(t.Context(), testTeam, "C1", store.RepliesCheckpoint(msgs[3]))
	require.NoError(t, err)
	assert.Equal(t, r4, fetched, "the fetch proves replies up to Slack's latest_reply, not the unseen one")
	targets, err := e.store.ThreadTargets(t.Context(), testTeam, "C1", "", 10)
	require.NoError(t, err)
	require.Len(t, targets, 1)
	assert.Equal(t, msgs[3], targets[0].TS)
}

func TestReconcileFreezesAConversationSlackNoLongerHas(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.openGap("C1", msgs[4], time.Now())
	stored := e.messages("C1")
	e.ws.RemoveConversation("C1")
	c := e.crawl(1)
	steps(t, &reconcile{c: c, conversation: "C1"})

	row := e.coverage("C1")
	assert.Equal(t, coverage.Partial, row.State)
	assert.Equal(t, coverage.ReasonNotFound, row.Reason)
	assert.Equal(t, stored, e.messages("C1"), "stored history stays")
	rows := []coverage.Listed{{Row: row, Joined: true}}
	assert.Empty(t, c.planReconcile(rows, map[string][]coverage.KnownGap{"C1": e.openGaps("C1")}, nil),
		"its open gap plans no reconcile")
}

func TestMembershipFlipDropsRun(t *testing.T) {
	e, msgs, _ := hydrated(t)
	e.openGap("C1", msgs[4], time.Now())
	r := &reconcile{c: e.crawl(1), conversation: "C1"}
	_, err := r.Step(t.Context())
	require.NoError(t, err)
	e.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("C1", false)
		return err
	})
	steps(t, r)
	assert.Len(t, e.openGaps("C1"), 1, "a left conversation is not reconciled")
	assert.NotEqual(t, coverage.Current, e.coverage("C1").State)
}
