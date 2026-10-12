//go:build integration

package sync

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// TestMembershipFlipsAcrossRuns crawls unjoined channels as the lowest tier,
// then lets a later run's bootstrap observe a join, a public leave, and a
// private leave, each through the Syncer as the daemon runs it.
func TestMembershipFlipsAcrossRuns(t *testing.T) {
	e := newEnv(t)
	created := e.now.Add(-days(200)).Unix()
	for _, c := range []fakeslack.SimConversation{
		{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: created},
		{ID: "C2", Name: "elsewhere", Kind: "channel", Created: created},
		{ID: "C3", Name: "closed", Kind: "channel", MembersOnly: true, Created: created},
		{ID: "G1", Name: "secret", Kind: "private", Member: true, Created: created},
	} {
		e.ws.AddConversation(c)
	}
	e.postSpread("C1", testUser, 40, days(60), days(1))
	c2 := e.postSpread("C2", testUser, 1200, days(120), days(1))
	e.postSpread("C3", testUser, 5, days(10), days(1))
	e.postSpread("G1", testUser, 30, days(60), days(1))

	s := NewSyncer(SyncerOptions{Store: e.store, Log: slog.New(slog.DiscardHandler)})
	crawlOnce := func() {
		t.Helper()
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- s.run(ctx, e.login) }()
		require.Eventually(t, func() bool {
			s.mu.Lock()
			c := s.crawls[e.login.Name()]
			s.mu.Unlock()
			return c != nil && idle(c.sched)()
		}, 30*time.Second, time.Millisecond)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	}
	crawlOnce()

	unjoined := e.coverage("C2")
	assert.Equal(t, coverage.Stale, unjoined.State)
	assert.True(t, unjoined.HistoryExhausted)
	assert.Equal(t, c2[0], unjoined.OldestTS)
	assert.False(t, unjoined.LastRescanAt.IsZero())
	assert.Equal(t, 1200, e.messages("C2"))
	assert.Equal(t, coverage.ReasonNotMember, e.coverage("C3").Reason)

	e.ws.SetMember("C2", true)
	e.ws.SetMember("C1", false)
	e.ws.SetMember("G1", false)
	for _, id := range []string{"C1", "C2", "G1"} {
		e.ws.Post(id, fakeslack.SimMessage{TS: e.ago(time.Hour, 9000), User: testUser})
	}
	before := len(e.historyCalls(""))
	crawlOnce()

	joined := e.coverage("C2")
	assert.Equal(t, coverage.Stale, joined.State, "the join's window pass finished")
	assert.Equal(t, c2[0], joined.OldestTS, "the unjoined coverage is kept")
	assert.True(t, joined.HistoryExhausted)
	assert.Equal(t, 1201, e.messages("C2"))

	left := e.coverage("C1")
	assert.Equal(t, coverage.Stale, left.State)
	assert.False(t, left.LastRescanAt.IsZero(), "a left public channel is rescanned")
	assert.Equal(t, 41, e.messages("C1"))

	frozen := e.coverage("G1")
	assert.Equal(t, coverage.Partial, frozen.State)
	assert.Equal(t, coverage.ReasonLeftPrivate, frozen.Reason)
	assert.Equal(t, 30, e.messages("G1"), "a left private channel keeps its history")
	g1, err := e.store.Conversation(t.Context(), testTeam, "G1")
	require.NoError(t, err)
	assert.Equal(t, store.TierJoined, store.TierOf(g1.Kind, g1.Joined, false))

	pages := map[string]int{}
	for _, f := range e.historyCalls("")[before:] {
		pages[f.Get("channel")]++
		if f.Get("channel") == "C1" {
			assert.NotEmpty(t, f.Get("oldest"), "a rescan is bounded below: %v", f)
		}
	}
	assert.Equal(t, map[string]int{"C1": 1, "C2": 1}, pages, "one page each: the rescan, and the join's first segment before it jumps to the kept coverage")
}
