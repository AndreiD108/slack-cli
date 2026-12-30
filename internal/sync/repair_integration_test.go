//go:build integration

package sync

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/sync/live/slackws"
)

// The feed drops; while it is down, messages older than the gap are edited,
// deleted, reacted to, and replied to, and an old subscribed thread gains a
// reply. The reconciliation closes the gap; the repair that follows re-reads
// the window and recovers the rest.
func TestFeedOutageIsRepaired(t *testing.T) {
	e := newEnv(t)
	sock := e.srv.ServeSocket()
	e.srv.ServePersonal(e.ws)
	e.ws.AddUser("U2")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: e.now.Add(-days(40)).Unix()})
	// 36 h stays inside the 2-weekday re-read window on any weekday.
	msgs := e.postSpread("C1", "U2", 10, 36*time.Hour, time.Hour)
	followed := e.ago(days(20), 1) // older than the re-read window, inside the thread age
	e.ws.Post("C1", fakeslack.SimMessage{TS: followed, User: "U2", Text: "followed parent"})
	r1 := e.ago(days(19), 2)
	e.ws.Reply("C1", followed, fakeslack.SimMessage{TS: r1, User: "U2", Text: "r1"})
	e.ws.SubscribeThread("C1", followed, r1)

	gate := make(chan struct{}, 1) // holds every reconnect until the test releases it
	ctx, cancel := context.WithCancel(t.Context())
	s := NewSyncer(SyncerOptions{
		Store: e.store, Log: slog.New(slog.DiscardHandler), Applier: apply.New(e.store, bus.New(), apply.Slack()),
		Socket: slackws.Options{PingInterval: time.Hour, Backoff: func(int) time.Duration {
			select {
			case <-gate:
			case <-ctx.Done():
			}
			return 0
		}},
	})
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, e.login) }()
	defer func() { cancel(); <-done }()

	state := func() coverage.State {
		row, _, err := coverage.Get(t.Context(), e.store.Reader(), testTeam, "C1")
		require.NoError(t, err)
		return row.State
	}
	owed := func() bool {
		_, ok, err := coverage.UnrepairedOutage(t.Context(), e.store.Reader(), testTeam)
		require.NoError(t, err)
		return ok
	}
	require.Eventually(t, func() bool { return state() == coverage.Current }, 30*time.Second, 5*time.Millisecond)
	require.Equal(t, 1, e.message("C1", followed).ReplyCount)
	require.False(t, owed(), "no outage yet")

	// Down: every change below is older than the gap's start.
	sock.Drop()
	require.Eventually(t, func() bool { return state() == coverage.Gap }, 5*time.Second, 5*time.Millisecond)
	during := fmt.Sprintf("%d.000201", time.Now().Unix())
	e.ws.Edit("C1", msgs[0], "edited while down", during)
	e.ws.Delete("C1", msgs[1])
	e.ws.React("C1", msgs[2], "eyes", "U2")
	r3 := fmt.Sprintf("%d.000202", time.Now().Unix())
	e.ws.Reply("C1", msgs[3], fakeslack.SimMessage{TS: r3, User: "U2", Text: "reply under an old parent"})
	r2 := fmt.Sprintf("%d.000203", time.Now().Unix())
	e.ws.Reply("C1", followed, fakeslack.SimMessage{TS: r2, User: "U2", Text: "reply in the followed thread"})
	time.Sleep(2 * time.Millisecond)
	gate <- struct{}{}

	require.NoError(t, sock.WaitConnected(t.Context(), 2))
	require.Eventually(t, func() bool { return state() == coverage.Current }, 30*time.Second, 5*time.Millisecond)
	require.Eventually(t, func() bool { return !owed() }, 30*time.Second, 5*time.Millisecond, "the outage is repaired")
	require.Eventually(t, func() bool {
		return e.count("SELECT COUNT(*) FROM messages WHERE conversation_id = 'C1' AND thread_ts IN (?, ?) AND ts <> thread_ts", msgs[3], followed) == 3
	}, 30*time.Second, 5*time.Millisecond, "the raised threads are drained")

	assert.Equal(t, "edited while down", e.message("C1", msgs[0]).Text, "an edit older than the gap is re-read")
	assert.True(t, e.message("C1", msgs[1]).Deleted, "a delete older than the gap is tombstoned")
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM reactions WHERE conversation_id = 'C1' AND ts = ?", msgs[2]), "a reaction older than the gap is stored")
	assert.Equal(t, "reply under an old parent", e.message("C1", r3).Text)
	assert.Equal(t, 1, e.message("C1", msgs[3]).ReplyCount)
	assert.Equal(t, "reply in the followed thread", e.message("C1", r2).Text, "recovered through the thread view or search")
	assert.Equal(t, 2, e.message("C1", followed).ReplyCount)
	assert.Equal(t, coverage.Current, state())
	assert.Empty(t, e.openGaps("C1"))
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM gaps WHERE scope = 'C1' AND closed_at IS NOT NULL AND repaired_at IS NOT NULL"),
		"the closed gap is marked repaired")
	assert.Zero(t, e.count("SELECT COUNT(*) FROM gaps WHERE repaired_at IS NULL"))
	assert.GreaterOrEqual(t, e.threadViews(), 1, "the thread view leg ran")
	assert.GreaterOrEqual(t, e.calls("search.messages"), 1, "the search leg ran")
	assert.True(t, e.repairCursor("C1").Done)
	for _, change := range []struct{ ts, kind string }{
		{msgs[0], "message_edited"},
		{msgs[1], "message_deleted"},
		{msgs[2], "reaction_added"},
		{r2, "message_created"},
		{r3, "message_created"},
	} {
		assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM change_journal WHERE ts = ? AND event_type = ?", change.ts, change.kind))
	}
	assert.Zero(t, e.count("SELECT COUNT(*) FROM change_journal WHERE ts IN (?, ?) AND event_type = 'message_edited'", msgs[3], followed))
}
