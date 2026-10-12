package sync

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// progressEnv is a progress logger over a settable status and snapshot and
// a buffer of its lines.
type progressEnv struct {
	p    *progress
	buf  bytes.Buffer
	mu   stdsync.Mutex
	stat wire.SyncLogin
	snap Snapshot
}

func newProgressEnv(every, settle time.Duration) *progressEnv {
	e := &progressEnv{}
	e.p = &progress{
		log:    slog.New(slog.NewTextHandler(&lockedWriter{e: e}, &slog.HandlerOptions{ReplaceAttr: dropTime})),
		every:  every,
		settle: settle,
		read: func(context.Context) (wire.SyncLogin, error) {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.stat, nil
		},
		snapshot: func() Snapshot {
			e.mu.Lock()
			defer e.mu.Unlock()
			return e.snap
		},
	}
	return e
}

type lockedWriter struct{ e *progressEnv }

func (w *lockedWriter) Write(b []byte) (int, error) {
	w.e.mu.Lock()
	defer w.e.mu.Unlock()
	return w.e.buf.Write(b)
}

func dropTime(_ []string, a slog.Attr) slog.Attr {
	if a.Key == slog.TimeKey {
		return slog.Attr{}
	}
	return a
}

func (e *progressEnv) set(phase string, pending int) {
	e.setRing(phase, "", pending)
}

func (e *progressEnv) setRing(phase, ring string, pending int) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.snap = Snapshot{Running: true, Phase: phase, Ring: ring, Pending: pending}
	e.stat.State, e.stat.Phase = stateOf(e.snap)
}

func (e *progressEnv) lines() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return strings.Split(strings.TrimSpace(e.buf.String()), "\n")
}

func (e *progressEnv) count() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.buf.Len() == 0 {
		return 0
	}
	return strings.Count(e.buf.String(), "\n")
}

func TestProgressPhaseLines(t *testing.T) {
	e := newProgressEnv(time.Hour, 0)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wait := e.p.start(ctx)
	defer wait()
	defer cancel()

	e.set("bootstrap", 1)
	e.p.phase("bootstrap")
	e.p.phase("bootstrap")
	require.Equal(t, 1, e.count(), "a repeated phase writes no second line")
	e.setRing("history", "7d dms", 3)
	e.p.phase("history")
	e.setRing("history", "7d channels", 2)
	e.p.phase("history")
	e.setRing("history", "7d channels", 2)
	e.p.phase("history")
	e.set("", 0)
	e.p.phase("")
	lines := e.lines()
	require.Len(t, lines, 4, "a line per ring transition, none for a repeated ring")
	assert.Contains(t, lines[0], `msg="sync progress" state=syncing phase=bootstrap unjoined`)
	assert.Contains(t, lines[1], `state=syncing phase=history ring="7d dms"`)
	assert.Contains(t, lines[2], `state=syncing phase=history ring="7d channels"`)
	assert.Contains(t, lines[3], "state=idle unjoined.done=0")
	assert.NotContains(t, lines[3], "phase=")
}

func TestProgressSettleCollapsesShortPhases(t *testing.T) {
	e := newProgressEnv(time.Hour, 40*time.Millisecond)
	ctx, cancel := context.WithCancel(context.Background())
	wait := e.p.start(ctx)
	defer wait()
	defer cancel()

	e.set("history", 5)
	e.p.phase("history")
	require.Eventually(t, func() bool { return e.count() == 1 }, time.Second, 5*time.Millisecond)
	e.set("reconcile", 6)
	e.p.phase("reconcile")
	time.Sleep(10 * time.Millisecond)
	e.set("history", 5)
	e.p.phase("history")
	time.Sleep(120 * time.Millisecond)
	assert.Equal(t, 1, e.count(), "a phase shorter than the settle writes nothing, and the return to the logged phase neither")
	e.set("reconcile", 6)
	e.p.phase("reconcile")
	require.Eventually(t, func() bool { return e.count() == 2 }, time.Second, 5*time.Millisecond)
	assert.Contains(t, e.lines()[1], "phase=reconcile")
}

func TestProgressTimerWhilePending(t *testing.T) {
	e := newProgressEnv(200*time.Millisecond, 0)
	ctx, cancel := context.WithCancel(context.Background())
	e.set("", 0)
	wait := e.p.start(ctx)
	defer wait()
	defer cancel()

	time.Sleep(300 * time.Millisecond)
	assert.Equal(t, 0, e.count(), "nothing pending, no timer line")
	e.set("history", 2)
	e.p.phase("history")
	require.Equal(t, 1, e.count())
	time.Sleep(100 * time.Millisecond)
	assert.Equal(t, 1, e.count(), "no timer line within the period after the phase line")
	require.Eventually(t, func() bool { return e.count() == 2 }, time.Second, 10*time.Millisecond)
	assert.Contains(t, e.lines()[1], "phase=history")
}

func TestStatusAttrs(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{ReplaceAttr: dropTime}))
	l := wire.SyncLogin{
		State: wire.SyncSyncing, Phase: "repair", Messages: 250000, MessagesPerMinute: new(int64(1200)),
		Tiers: wire.SyncTiers{
			Segments: []wire.SyncSegment{
				{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 64}},
				{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 40, Exhausted: 25, Capped: 15, Remaining: 24, RatePerHour: 81.7, ETASeconds: 7800}},
			},
			Repair:   &wire.SyncProgress{Done: 6, Remaining: 58},
			Unjoined: wire.SyncUnjoined{History: wire.SyncProgress{Done: 40, Exhausted: 40, Remaining: 2}, NotMember: 5, RescanEvery: "24h"},
		},
		Feed:      wire.SyncFeed{State: wire.FeedLive, Current: 60, Reconciling: 4},
		LastError: &wire.SyncLastError{Unit: "history/C0123", At: "2026-10-10T01:00:00Z", Message: "slackapi: conversations.history: slack error ratelimited"},
	}
	log.Info("sync progress", statusAttrs(l, "")...)
	assert.Equal(t, `level=INFO msg="sync progress" state=syncing phase=repair 7d.done=64 7d.remaining=0 `+
		`60d.done=40 60d.exhausted=25 60d.capped=15 60d.remaining=24 60d.eta=2h10m0s repair.done=6 repair.remaining=58 unjoined.done=40 unjoined.remaining=2 `+
		`unjoined.not_member=5 feed.state=live feed.current=60 feed.reconciling=4 messages=250000 messages_per_minute=1200 `+
		`last_error.unit=history/C0123 last_error.at=2026-10-10T01:00:00Z `+
		`last_error.message="slackapi: conversations.history: slack error ratelimited"`+"\n", buf.String())
}

func TestProgressOverlappingEmissionsWriteOnce(t *testing.T) {
	e := newProgressEnv(50*time.Millisecond, 0)
	release := make(chan struct{})
	var reads atomic.Int32
	e.p.read = func(context.Context) (wire.SyncLogin, error) {
		if reads.Add(1) == 1 {
			<-release
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.stat, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.set("history", 2)
	wait := e.p.start(ctx)
	defer wait()
	defer cancel()

	go e.p.phase("history")
	require.Eventually(t, func() bool { return reads.Load() == 1 }, time.Second, time.Millisecond, "the phase read is in flight")
	time.Sleep(120 * time.Millisecond)
	close(release)
	time.Sleep(20 * time.Millisecond)
	assert.Equal(t, 1, e.count(), "the timer ticks that waited behind the phase read see its line and write none")
	assert.Equal(t, int32(1), reads.Load())
}

func TestProgressTimerIdleCadence(t *testing.T) {
	e := newProgressEnv(30*time.Millisecond, 0)
	var reads atomic.Int32
	e.p.read = func(context.Context) (wire.SyncLogin, error) {
		reads.Add(1)
		return wire.SyncLogin{}, errors.New("db closed")
	}
	ctx, cancel := context.WithCancel(context.Background())
	e.set("history", 1)
	wait := e.p.start(ctx)
	defer wait()
	defer cancel()

	time.Sleep(200 * time.Millisecond)
	n := reads.Load()
	assert.LessOrEqual(t, n, int32(8), "a failed read waits a full period before the next; got %d reads", n)
	assert.GreaterOrEqual(t, n, int32(3))
	assert.Equal(t, int(n), e.count(), "one warning per failed read")
}
