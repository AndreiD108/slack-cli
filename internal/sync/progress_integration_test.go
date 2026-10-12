//go:build integration

package sync

import (
	"bytes"
	"context"
	"log/slog"
	"regexp"
	"slices"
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

// TestProgressRatesDuringACrawl runs a first crawl over member conversations
// and reads the window tier's ETA and the message rate from the progress
// lines: present while the window is pending once one conversation finished,
// gone when idle.
func TestProgressRatesDuringACrawl(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	old := e.now.Add(-days(200)).Unix()
	for _, id := range []string{"C1", "C2", "C3", "C4", "C5", "C6"} {
		e.ws.AddConversation(fakeslack.SimConversation{ID: id, Name: "chan-" + id, Kind: "channel", Member: true, Created: old})
		e.postSpread(id, "U2", 250, days(29), 0)
	}

	var buf bytes.Buffer
	var mu stdsync.Mutex
	log := slog.New(slog.NewTextHandler(&lockedBuf{buf: &buf, mu: &mu}, nil))
	e.login = newLogin(e.srv.URL, 15*time.Millisecond)
	settle := time.Duration(0)
	s := NewSyncer(SyncerOptions{Store: e.store, Log: log, PhaseSettle: &settle, ProgressEvery: 10 * time.Millisecond, Workers: 1})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, e.login) }()
	lines := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if strings.Contains(l, `msg="sync progress"`) {
				out = append(out, l)
			}
		}
		return out
	}
	require.Eventually(t, func() bool {
		ls := lines()
		return len(ls) > 0 && strings.Contains(ls[len(ls)-1], "state=idle ")
	}, 60*time.Second, 5*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	ls := lines()
	eta := regexp.MustCompile(` window\.done=([1-5]) window\.remaining=[1-5] window\.eta=\S+ `)
	rate := regexp.MustCompile(` messages_per_minute=([1-9]\d*)`)
	var sawETA, sawRate bool
	for _, l := range ls {
		if !strings.Contains(l, "state=syncing ") {
			continue
		}
		sawETA = sawETA || eta.MatchString(l)
		sawRate = sawRate || rate.MatchString(l)
	}
	assert.True(t, sawETA, "no window ETA while pending in:\n%s", strings.Join(ls, "\n"))
	assert.True(t, sawRate, "no message rate while syncing in:\n%s", strings.Join(ls, "\n"))
	last := ls[len(ls)-1]
	assert.NotContains(t, last, ".eta=")
	assert.NotContains(t, last, "messages_per_minute")
}

// TestProgressFullPendingAfterTheFloorMovesOlder raises the history floor
// of an idle crawl whose conversation stopped at the old floor: a later
// progress line counts the full tier pending again, and the last one counts
// it done, capped at the new floor.
func TestProgressFullPendingAfterTheFloorMovesOlder(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", "U2", 50, days(29), 0)
	e.postSpread("C1", "U2", 300, days(400), days(31))

	var buf bytes.Buffer
	var mu stdsync.Mutex
	log := slog.New(slog.NewTextHandler(&lockedBuf{buf: &buf, mu: &mu}, nil))
	e.login = newLogin(e.srv.URL, time.Millisecond)
	e.login.setFloor(e.now.Add(-days(60)))
	settle := time.Duration(0)
	s := NewSyncer(SyncerOptions{Store: e.store, Log: log, PhaseSettle: &settle})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.run(ctx, e.login) }()
	lines := func() []string {
		mu.Lock()
		defer mu.Unlock()
		var out []string
		for _, l := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
			if strings.Contains(l, `msg="sync progress"`) {
				out = append(out, l)
			}
		}
		return out
	}
	const capped = "full.done=1 full.exhausted=0 full.capped=1 full.remaining=0"
	idleCapped := func(from int) func() bool {
		return func() bool {
			ls := lines()
			return len(ls) > from && strings.Contains(ls[len(ls)-1], "state=idle ") && strings.Contains(ls[len(ls)-1], capped)
		}
	}
	require.Eventually(t, idleCapped(0), 30*time.Second, 5*time.Millisecond)
	raised := len(lines())

	e.login.setFloor(e.now.Add(-days(120)))
	s.Replan()
	require.Eventually(t, idleCapped(raised), 30*time.Second, 5*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	after := lines()[raised:]
	pending := slices.ContainsFunc(after, func(l string) bool {
		return strings.Contains(l, "state=syncing ") && strings.Contains(l, "full.done=0 full.remaining=1")
	})
	assert.True(t, pending, "no line with the full tier pending after the raise in:\n%s", strings.Join(after, "\n"))
}
