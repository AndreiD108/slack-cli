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

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
)

func TestCrawlSurvivesRestartMidHydration(t *testing.T) {
	e := newEnv(t)
	e.ws.Plan = "free"
	e.ws.AddUser("U2")
	e.ws.AddUser("U3")
	old, recent := e.now.Add(-days(200)).Unix(), e.now.Add(-days(10)).Unix()
	for _, c := range []fakeslack.SimConversation{
		{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: old, HiddenBefore: e.ago(days(90), 0)},
		{ID: "C2", Name: "elsewhere", Kind: "channel", Created: old},
		{ID: "G1", Name: "secret", Kind: "private", Member: true, Created: recent},
		{ID: "D1", Kind: "im", Peer: "U2", Created: recent},
		{ID: "M1", Name: "mpdm", Kind: "mpim", Created: recent},
	} {
		e.ws.AddConversation(c)
	}
	recent7 := e.postSpread("C1", "U2", 1500, days(6), 0)
	e.postSpread("C1", "U3", 300, days(89), days(31))
	e.postSpread("C1", "U3", 200, days(200), days(91)) // hidden by the plan
	for i := range 3 {
		e.ws.Reply("C1", recent7[1400], fakeslack.SimMessage{TS: e.ago(time.Hour, 9000+i), User: "U2"})
	}
	e.postSpread("C2", "U2", 30, days(5), 0)
	e.postSpread("G1", testUser, 50, days(9), 0)
	e.postSpread("D1", "U2", 20, days(9), 0)
	e.postSpread("M1", "U3", 10, days(9), 0)
	const visible = 1500 + 300 + 3 + 30 + 50 + 20 + 10

	dir := t.TempDir()
	first := openStore(t, dir)
	e.login = newLogin(e.srv.URL, 40*time.Millisecond)
	s := NewSyncer(SyncerOptions{Store: first, Log: slog.New(slog.DiscardHandler)})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, e.login) }()
	require.Eventually(t, func() bool {
		n, err := first.MessageCount(t.Context(), testTeam)
		return err == nil && n >= 999
	}, 10*time.Second, time.Millisecond)
	row, _, err := coverage.Get(t.Context(), first.Reader(), testTeam, "C1")
	require.NoError(t, err)
	require.Equal(t, coverage.Hydrating, row.State, "stopped inside the first segment")
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	require.NoError(t, first.Close())

	e.store = openStore(t, dir)
	e.login = newLogin(e.srv.URL, time.Millisecond)
	e.run(2)

	assert.Equal(t, visible, e.count("SELECT COUNT(*) FROM messages WHERE team_id = ?", testTeam))
	assert.Equal(t, visible, e.count("SELECT COUNT(*) FROM change_journal WHERE team_id = ? AND event_type = 'message_created'", testTeam))
	assert.Zero(t, e.count("SELECT COUNT(*) FROM change_journal WHERE event_type <> 'message_created'"), "hydration and replay do not invent edits")
	assert.Equal(t, 30, e.messages("C2"), "unjoined history is read last")
	c2 := e.coverage("C2")
	assert.Equal(t, coverage.ReasonPlanLimit, c2.Reason, "an old channel on a free plan may hide history")
	assert.False(t, c2.LastRescanAt.IsZero())

	c1 := e.coverage("C1")
	assert.Equal(t, coverage.Partial, c1.State)
	assert.Equal(t, coverage.ReasonPlanLimit, c1.Reason)
	for _, id := range []string{"G1", "D1", "M1"} {
		row := e.coverage(id)
		assert.Equal(t, coverage.Stale, row.State, id)
		assert.True(t, row.HistoryExhausted, id)
	}
	assert.Equal(t, 3, e.count("SELECT COUNT(*) FROM users"))

	seen := map[string]int{}
	repeats := 0
	for _, f := range e.historyCalls("") {
		key := fmt.Sprint(f.Get("channel"), "|", f.Get("latest"), "|", f.Get("oldest"), "|", f.Get("inclusive"))
		if seen[key]++; seen[key] > 1 {
			repeats++
		}
	}
	assert.LessOrEqual(t, repeats, 2, "after the restart only pages in flight at the stop are fetched again")
}
