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

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
)

// TestProgressLinesPerPhase runs a first crawl over fakeslack and reads the
// `sync progress` lines: one per phase and segment ring the crawl passes
// through, idle last.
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
	stage := regexp.MustCompile(` phase=(\w+)(?: ring=("[^"]+"|\S+))?`)
	var stages []string
	for _, l := range lines {
		assert.Contains(t, l, "login=sim ")
		if m := stage.FindStringSubmatch(l); m != nil {
			stages = append(stages, strings.TrimSuffix(m[1]+"/"+strings.Trim(m[2], `"`), "/"))
		}
	}
	for _, want := range []string{"bootstrap", "history/7d channels", "history/30d channels", "history/all channels", "history/unjoined"} {
		assert.Contains(t, stages, want, "phases and rings logged: %v", stages)
	}
	last := lines[len(lines)-1]
	assert.Contains(t, last, "state=idle ")
	assert.Contains(t, last, "7d.done=1 7d.remaining=0 30d.done=1 30d.remaining=0 60d.done=1 60d.remaining=0 "+
		"all.done=1 all.remaining=0 unjoined.done=1 unjoined.remaining=0")
	assert.Contains(t, last, "messages=1530")
	assert.NotContains(t, out, "last_error")
}

// TestProgressRatesDuringACrawl runs a first crawl over member conversations
// and reads the 7d tier's ETA and the message rate from the progress
// lines: present while the tier is pending once one conversation finished,
// gone when idle.
func TestProgressRatesDuringACrawl(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	old := e.now.Add(-days(200)).Unix()
	for i, id := range []string{"C1", "C2", "C3", "C4", "C5", "C6"} {
		e.ws.AddConversation(fakeslack.SimConversation{ID: id, Name: "chan-" + id, Kind: "channel", Member: true, Created: old})
		n := 250 // one page: done with the 7d segment in the second round
		if i >= 3 {
			n = 2500 // three pages: still pending then
		}
		e.postSpread(id, "U2", n, days(6), 0)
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
	eta := regexp.MustCompile(` 7d\.done=([1-5]) 7d\.remaining=[1-5] 7d\.eta=\S+ `)
	rate := regexp.MustCompile(` messages_per_minute=([1-9]\d*)`)
	var sawETA, sawRate bool
	for _, l := range ls {
		if !strings.Contains(l, "state=syncing ") {
			continue
		}
		sawETA = sawETA || eta.MatchString(l)
		sawRate = sawRate || rate.MatchString(l)
	}
	assert.True(t, sawETA, "no 7d ETA while pending in:\n%s", strings.Join(ls, "\n"))
	assert.True(t, sawRate, "no message rate while syncing in:\n%s", strings.Join(ls, "\n"))
	last := ls[len(ls)-1]
	assert.NotContains(t, last, ".eta=")
	assert.NotContains(t, last, "messages_per_minute")
}

// TestProgressLastSegmentPendingAfterTheFloorMovesOlder raises the history floor
// of an idle crawl whose conversation stopped at the old floor: a later
// progress line counts the last segment pending again, and the last one counts
// it done, capped at the new floor.
func TestProgressLastSegmentPendingAfterTheFloorMovesOlder(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: e.now.Add(-days(400)).Unix()})
	e.postSpread("C1", "U2", 50, days(29), 0)
	e.postSpread("C1", "U2", 300, days(400), days(31))

	var buf bytes.Buffer
	var mu stdsync.Mutex
	log := slog.New(slog.NewTextHandler(&lockedBuf{buf: &buf, mu: &mu}, nil))
	e.login = newLogin(e.srv.URL, time.Millisecond)
	e.login.setHistory(authreg.History{Days: 60, AnchorAt: e.now})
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
	idleCapped := func(from int, tier string) func() bool {
		capped := tier + ".done=1 " + tier + ".exhausted=0 " + tier + ".capped=1 " + tier + ".remaining=0"
		return func() bool {
			ls := lines()
			return len(ls) > from && strings.Contains(ls[len(ls)-1], "state=idle ") && strings.Contains(ls[len(ls)-1], capped)
		}
	}
	require.Eventually(t, idleCapped(0, "60d"), 30*time.Second, 5*time.Millisecond)
	raised := len(lines())

	e.login.setHistory(authreg.History{Days: 120, AnchorAt: e.now})
	s.Replan()
	require.Eventually(t, idleCapped(raised, "120d"), 30*time.Second, 5*time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	after := lines()[raised:]
	pending := slices.ContainsFunc(after, func(l string) bool {
		return strings.Contains(l, "state=syncing ") && strings.Contains(l, "120d.done=0 120d.remaining=1")
	})
	assert.True(t, pending, "no line with the last segment pending after the raise in:\n%s", strings.Join(after, "\n"))
}
