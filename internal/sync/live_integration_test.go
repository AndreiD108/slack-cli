//go:build integration

package sync

import (
	"context"
	"fmt"
	"log/slog"
	stdsync "sync"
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

func TestFeedGapIsReconciled(t *testing.T) {
	e := newEnv(t)
	sock := e.srv.ServeSocket()
	e.ws.AddUser("U2")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: e.now.Add(-days(9)).Unix()})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "elsewhere", Kind: "channel", Created: e.now.Add(-days(9)).Unix()})
	e.postSpread("C1", "U2", 40, days(8), time.Hour)
	e.postSpread("C2", "U2", 5, days(8), time.Hour)

	var mu stdsync.Mutex
	var published []bus.Event
	b := bus.New()
	b.Subscribe(func(ev bus.Event) { mu.Lock(); published = append(published, ev); mu.Unlock() })
	gate := make(chan struct{}, 1) // holds every reconnect until the test releases it
	ctx, cancel := context.WithCancel(t.Context())
	s := NewSyncer(SyncerOptions{
		Store: e.store, Log: slog.New(slog.DiscardHandler), Applier: apply.New(e.store, b, apply.Slack()),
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

	state := func(conv string) coverage.State {
		row, _, err := coverage.Get(t.Context(), e.store.Reader(), testTeam, conv)
		require.NoError(t, err)
		return row.State
	}
	require.Eventually(t, func() bool { return state("C1") == coverage.Current }, 30*time.Second, 5*time.Millisecond,
		"hydrated, then reconciled once the feed is live: state %s, feed %+v", state("C1"), s.feeds["sim"].Status())
	require.Empty(t, e.openGaps("C2"), "unjoined channels get no gaps")

	// Live: two new messages arrive through the feed.
	sec := time.Now().Unix()
	older, last := fmt.Sprintf("%d.000101", sec), fmt.Sprintf("%d.000102", sec)
	for _, ts := range []string{older, last} {
		e.ws.Post("C1", fakeslack.SimMessage{TS: ts, User: "U2", Text: "live"})
		require.NoError(t, sock.Push(t.Context(), map[string]any{"type": "message", "channel": "C1", "ts": ts, "user": "U2", "text": "live"}))
	}
	require.Eventually(t, func() bool { mu.Lock(); defer mu.Unlock(); return len(published) == 2 }, 5*time.Second, 5*time.Millisecond)

	// Down: changes made while the reconnect is held are missed by the feed.
	// The gap starts at the newest applied message, last.
	sock.Drop()
	require.Eventually(t, func() bool { return state("C1") == coverage.Gap }, 5*time.Second, 5*time.Millisecond)
	during := fmt.Sprintf("%d.000201", time.Now().Unix())
	e.ws.Post("C1", fakeslack.SimMessage{TS: during, User: "U2", Text: "missed"})
	e.ws.Reply("C1", last, fakeslack.SimMessage{TS: fmt.Sprintf("%d.000202", time.Now().Unix()), User: "U2", Text: "reply"})
	e.ws.Edit("C1", last, "edited while down", during)
	e.ws.Edit("C1", older, "edited before the gap", during)
	time.Sleep(2 * time.Millisecond)
	gate <- struct{}{}

	require.NoError(t, sock.WaitConnected(t.Context(), 2))
	require.Eventually(t, func() bool { return state("C1") == coverage.Current }, 30*time.Second, 5*time.Millisecond)
	assert.Equal(t, "missed", e.message("C1", during).Text)
	assert.Equal(t, "edited while down", e.message("C1", last).Text)
	assert.Equal(t, 1, e.message("C1", last).ReplyCount)
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM messages WHERE conversation_id = 'C1' AND thread_ts = ? AND ts <> thread_ts", last),
		"the reply under the changed parent is fetched")
	assert.Equal(t, "live", e.message("C1", older).Text, "a change older than the gap is not recovered")
	assert.Empty(t, e.openGaps("C1"))
	for _, ts := range []string{older, last, during} {
		assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM change_journal WHERE ts = ? AND event_type = 'message_created'", ts))
	}
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM change_journal WHERE ts = ? AND event_type = 'message_edited'", last))
	assert.Zero(t, e.count("SELECT COUNT(*) FROM change_journal WHERE ts = ? AND event_type = 'message_edited'", older))
	assert.Equal(t, 1, e.count("SELECT COUNT(*) FROM gaps WHERE scope = 'C1' AND closed_at IS NOT NULL AND from_ts = ?", last),
		"the closed gap began at the newest applied message and stays as the downtime record")
}
