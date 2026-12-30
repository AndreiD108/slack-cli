package sync

import (
	"context"
	"log/slog"
	stdsync "sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Progress log defaults: a line every ProgressEvery while units are pending,
// and one when the phase changes and holds for PhaseSettle. The settle keeps
// a one-page reconcile (a thread reply arriving while idle or hydrating)
// from writing two lines.
const (
	ProgressEvery = 5 * time.Minute
	PhaseSettle   = 5 * time.Second
)

// progress writes one login's `sync progress` lines: the counts `sync
// status` reports, on a phase change and on a timer while work is pending.
type progress struct {
	log      *slog.Logger
	every    time.Duration
	settle   time.Duration
	read     func(ctx context.Context) (wire.SyncLogin, error) // the login's status
	snapshot func() Snapshot

	mu    stdsync.Mutex
	ctx   context.Context // set by start; nil before
	timer *time.Timer     // pending settle

	// emit serializes one line's eligibility check, read, and bookkeeping,
	// so the timer and a settled phase never write the same line twice.
	emit      stdsync.Mutex
	lastPhase string    // phase and ring of the last line
	logged    time.Time // when the last line was written; zero before one
}

// start writes the timer lines on its own goroutine until ctx ends; phase
// lines come through phase. Returns when the goroutine has ended.
func (p *progress) start(ctx context.Context) (wait func()) {
	p.mu.Lock()
	p.ctx = ctx
	p.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer p.stop()
		p.run(ctx)
	}()
	return func() { <-done }
}

func (p *progress) run(ctx context.Context) {
	next := time.Now().Add(p.every)
	for {
		t := time.NewTimer(time.Until(next))
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		logged := p.write(ctx, func(snap Snapshot, logged time.Time) bool {
			return time.Since(logged) >= p.every && snap.Pending > 0
		})
		// One period after the last line, so a phase line delays the timer
		// line; never sooner than one period from now.
		next = time.Now().Add(p.every)
		if after := logged.Add(p.every); after.After(next) {
			next = after
		}
	}
}

// phase is the scheduler's OnPhase hook: a line after the settle, unless the
// phase and ring moved on or equal the last line's.
func (p *progress) phase(string) {
	p.mu.Lock()
	if p.timer != nil {
		p.timer.Stop()
	}
	if p.settle > 0 {
		p.timer = time.AfterFunc(p.settle, p.settled)
	}
	p.mu.Unlock()
	if p.settle == 0 {
		p.settled()
	}
}

func (p *progress) settled() {
	p.mu.Lock()
	ctx := p.ctx
	p.mu.Unlock()
	if ctx == nil || ctx.Err() != nil {
		return
	}
	p.write(ctx, func(snap Snapshot, logged time.Time) bool {
		return logged.IsZero() || stage(snap.Phase, snap.Ring) != p.lastPhase
	})
}

func (p *progress) stop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.timer != nil {
		p.timer.Stop()
	}
}

// write reads the status and logs it when due holds for the snapshot and
// the last line's time, under the emit lock. Returns when the last line was
// written.
func (p *progress) write(ctx context.Context, due func(snap Snapshot, logged time.Time) bool) time.Time {
	p.emit.Lock()
	defer p.emit.Unlock()
	snap := p.snapshot()
	if !due(snap, p.logged) {
		return p.logged
	}
	l, err := p.read(ctx)
	if ctx.Err() != nil {
		return p.logged
	}
	if err != nil {
		p.log.Warn("sync progress not read", "error", err)
		return p.logged
	}
	ring := ""
	if l.Phase == snap.Phase {
		ring = snap.Ring
	}
	p.log.Info("sync progress", statusAttrs(l, ring)...)
	p.lastPhase, p.logged = stage(l.Phase, ring), time.Now()
	return p.logged
}

// stage is a phase and the ring it works, as the last line compares them.
func stage(phase, ring string) string {
	if ring == "" {
		return phase
	}
	return phase + "/" + ring
}

// statusAttrs renders a login's status as log attributes: state, phase and
// ring, done, remaining, and ETA per tier, the feed, and the message count
// and rate. Each history segment is a group named by segmentName, e.g. "30d".
func statusAttrs(l wire.SyncLogin, ring string) []any {
	attrs := []any{"state", l.State}
	if l.Phase != "" {
		attrs = append(attrs, "phase", l.Phase)
	}
	if ring != "" {
		attrs = append(attrs, "ring", ring)
	}
	for _, s := range l.Tiers.Segments {
		attrs = append(attrs, tierGroup(segmentName(s.UntilDays), s.SyncProgress))
	}
	if r := l.Tiers.Repair; r != nil {
		attrs = append(attrs, tierGroup("repair", *r))
	}
	u := l.Tiers.Unjoined
	frozen := []any{"not_member", u.NotMember}
	if u.NotFound > 0 {
		frozen = append(frozen, "not_found", u.NotFound)
	}
	attrs = append(attrs,
		tierGroup("unjoined", u.History, frozen...),
		slog.Group("feed", "state", l.Feed.State, "current", l.Feed.Current, "reconciling", l.Feed.Reconciling),
		"messages", l.Messages,
	)
	if n := l.MessagesPerMinute; n != nil {
		attrs = append(attrs, "messages_per_minute", *n)
	}
	if e := l.LastError; e != nil {
		attrs = append(attrs, slog.Group("last_error", "unit", e.Unit, "at", e.At, "message", e.Message))
	}
	return attrs
}

// tierGroup is one tier's done (split when some stopped at the floor) and
// remaining, its ETA when known, then extra.
func tierGroup(name string, p wire.SyncProgress, extra ...any) slog.Attr {
	args := []any{"done", p.Done}
	if p.Capped > 0 {
		args = append(args, "exhausted", p.Exhausted, "capped", p.Capped)
	}
	args = append(args, "remaining", p.Remaining)
	if p.ETASeconds > 0 {
		args = append(args, "eta", (time.Duration(p.ETASeconds) * time.Second).String())
	}
	return slog.Group(name, append(args, extra...)...)
}
