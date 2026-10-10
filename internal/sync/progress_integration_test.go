//go:build integration

package sync

import (
	"bytes"
	"context"
	"log/slog"
	"regexp"
	"strings"
	stdsync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
)

// TestProgressLinesPerPhase runs a first crawl over fakeslack and reads the
// `sync progress` lines: one per phase the crawl passes through, idle last.
func TestProgressLinesPerPhase(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	old := e.now.Add(-days(200)).Unix()
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: old})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "elsewhere", Kind: "channel", Created: old})
	e.postSpread("C1", "U2", 1200, days(29), 0)
	e.postSpread("C1", "U2", 300, days(120), days(31))
	e.postSpread("C2", "U2", 30, days(5), 0)

	var buf bytes.Buffer
	var mu stdsync.Mutex
	log := slog.New(slog.NewTextHandler(&lockedBuf{buf: &buf, mu: &mu}, nil))
	e.login = newLogin(e.srv.URL, time.Millisecond)
	settle := time.Duration(0)
	s := NewSyncer(SyncerOptions{Store: e.store, Log: log, PhaseSettle: &settle})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, e.login) }()
	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return strings.Contains(buf.String(), "state=idle ")
	}, 30*time.Second, 5*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	mu.Lock()
	out := buf.String()
	mu.Unlock()
	var lines []string
	for _, l := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.Contains(l, `msg="sync progress"`) {
			lines = append(lines, l)
		}
	}
	require.NotEmpty(t, lines, "no progress line in:\n%s", out)
	phase := regexp.MustCompile(` phase=(\w+)`)
	var phases []string
	for _, l := range lines {
		assert.Contains(t, l, "login=sim ")
		if m := phase.FindStringSubmatch(l); m != nil {
			phases = append(phases, m[1])
		}
	}
	for _, want := range []string{"bootstrap", "window", "full", "unjoined"} {
		assert.Contains(t, phases, want, "phases logged: %v", phases)
	}
	last := lines[len(lines)-1]
	assert.Contains(t, last, "state=idle ")
	assert.Contains(t, last, "window.done=1 window.remaining=0 full.done=1 full.remaining=0 unjoined.done=1 unjoined.remaining=0")
	assert.Contains(t, last, "messages=1530")
	assert.NotContains(t, out, "last_error")
}
