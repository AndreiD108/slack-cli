// Package sync is the daemon's per-login synchronization: a priority
// scheduler whose work units are derived from the store's coverage rows,
// and the units that hydrate the archive from Slack.
package sync

import (
	"context"
	"errors"
	"log/slog"
	stdsync "sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// Class is a work unit's priority class; a lower value runs first.
type Class int

// Priority classes, highest first. Each class is declared here once; later
// work adds units in a class through a Planner, never by editing the
// scheduler.
const (
	ClassBootstrap Class = iota // identity, conversations, users, group DM members
	ClassReconcile              // close gaps after the feed was down; fetch changed threads
	ClassRepair                 // catch up what an outage hid from the reconciliation
	ClassHistory                // history segments, then unjoined public channels
	ClassRefresh                // organization resources
)

var classNames = [...]string{"bootstrap", "reconcile", "repair", "history", "refresh"}

func (c Class) String() string { return classNames[c] }

// Unit is resumable work. Step does one bounded piece, normally one Slack
// page and its commit, and reports done when nothing is left. The scheduler
// picks the best ready unit before every step, so a higher class preempts a
// lower one between pages.
type Unit interface {
	// Key names the resource the unit works on; one unit per key runs at a
	// time, and a re-plan with the same key keeps the running unit.
	Key() string
	Class() Class
	Step(ctx context.Context) (done bool, err error)
}

// Rotating is a unit that takes turns in a ring: the units of one class and
// rank step one page each in plan order, a stepped unit moving behind the
// others. A class starts a rank only when no lower one is left, except
// units backing off. A re-plan updates the ring.
type Rotating interface {
	Unit
	Ring() Ring
}

// Ring is a rotating unit's place: Rank orders the rings of a class, lowest
// first; Name labels it in the scheduler's snapshot.
type Ring struct {
	Rank int
	Name string
}

// Planner derives units from durable state. Units come in priority order
// within their class.
type Planner func(ctx context.Context) ([]Unit, error)

// Options configure a Scheduler.
type Options struct {
	Planners []Planner
	// Workers bounds the units in flight; default 2. The pace clock is the
	// real limiter.
	Workers int
	// Changed returns a channel closed when durable state changed; the
	// scheduler takes it before planning and re-plans when it closes.
	Changed func() <-chan struct{}
	Log     *slog.Logger
	Now     func() time.Time
	// Backoff is the wait after a unit's nth consecutive failure.
	Backoff func(failures int) time.Duration
	// OnPhase runs on the scheduler's goroutine when the published phase or
	// ring changes; "" is idle.
	OnPhase func(phase string)
}

// Scheduler runs one login's units until its context ends.
type Scheduler struct {
	opts Options
	poke chan struct{}
	tail int // next order behind every planned unit; Run's goroutine only

	mu   stdsync.Mutex
	snap Snapshot
}

// Snapshot is the scheduler's live state.
type Snapshot struct {
	Running   bool   // the first plan is published and Run has not returned
	Phase     string // class of the best pending unit; "" when idle
	Ring      string // ring name of the best pending unit when it rotates
	Pending   int    // units planned and not finished
	LastError *UnitError
}

// UnitError is the most recent step or planning failure.
type UnitError struct {
	Unit    string
	Message string
	At      time.Time
}

// NewScheduler builds a scheduler.
func NewScheduler(opts Options) *Scheduler {
	if opts.Workers <= 0 {
		opts.Workers = 2
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Backoff == nil {
		opts.Backoff = DefaultBackoff
	}
	if opts.Changed == nil {
		opts.Changed = func() <-chan struct{} { return nil }
	}
	if opts.Log == nil {
		opts.Log = slog.New(slog.DiscardHandler)
	}
	return &Scheduler{opts: opts, poke: make(chan struct{}, 1)}
}

// DefaultBackoff waits 5 s after the first failure, doubling up to 10 min.
func DefaultBackoff(failures int) time.Duration {
	d := 5 * time.Second
	for i := 1; i < failures && d < 10*time.Minute; i++ {
		d *= 2
	}
	return min(d, 10*time.Minute)
}

// Replan asks for a re-plan; units call it when they learn of new work that
// no coverage change announces.
func (s *Scheduler) Replan() {
	select {
	case s.poke <- struct{}{}:
	default:
	}
}

// Snapshot returns the live state.
func (s *Scheduler) Snapshot() Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

type entry struct {
	unit     Unit
	class    Class
	ring     *Ring // nil for a unit that does not rotate
	order    int
	running  bool
	dropped  bool // gone from the latest plan; removed when its step returns
	failures int
	lastErr  string // the failure logged for the current streak
	retryAt  time.Time
}

type result struct {
	key  string
	done bool
	err  error
}

// Run plans and steps units until ctx ends, then waits for running steps.
func (s *Scheduler) Run(ctx context.Context) error {
	defer s.stopped()
	entries := map[string]*entry{}
	results := make(chan result)
	inFlight := 0
	replan := true
	var changed <-chan struct{}
	var planRetry time.Time
	planFailures := 0

	for {
		// A change signaled during the last step re-plans before the next
		// dispatch, so a new higher-class unit preempts at the page boundary.
		select {
		case <-changed:
			replan, changed = true, nil
		case <-s.poke:
			replan = true
		default:
		}
		now := s.opts.Now()
		resume := foreground.Paused(ctx)
		if resume == nil && replan && !now.Before(planRetry) {
			changed = s.opts.Changed()
			if err := s.plan(ctx, entries); err != nil {
				if ctx.Err() != nil {
					break
				}
				planFailures++
				planRetry = now.Add(s.opts.Backoff(planFailures))
				s.recordError("plan", err)
			} else {
				replan, planFailures, planRetry = false, 0, time.Time{}
			}
		}
		for resume == nil && inFlight < s.opts.Workers {
			e := best(entries, now)
			if e == nil {
				break
			}
			e.running = true
			inFlight++
			go func(key string, u Unit) {
				var done bool
				err := foreground.Wait(ctx)
				if err == nil {
					done, err = u.Step(ctx)
				}
				results <- result{key: key, done: done, err: err}
			}(e.unit.Key(), e.unit)
		}
		s.publish(entries)

		wait := nextRetry(entries, now)
		if replan && !planRetry.IsZero() && (wait == 0 || planRetry.Sub(now) < wait) {
			wait = planRetry.Sub(now)
		}
		var timer *time.Timer
		var fire <-chan time.Time
		if wait > 0 {
			timer = time.NewTimer(wait)
			fire = timer.C
		}
		select {
		case <-ctx.Done():
		case r := <-results:
			inFlight--
			if s.finish(ctx, entries, r) {
				replan = true
			}
		case <-changed:
			replan, changed = true, nil
		case <-s.poke:
			replan = true
		case <-fire:
		case <-resume:
		}
		if timer != nil {
			timer.Stop()
		}
		if ctx.Err() != nil {
			break
		}
	}
	for ; inFlight > 0; inFlight-- {
		<-results
	}
	return ctx.Err()
}

// finish applies a step result and reports whether a re-plan is due.
func (s *Scheduler) finish(ctx context.Context, entries map[string]*entry, r result) bool {
	e := entries[r.key]
	e.running = false
	if e.ring != nil {
		e.order = s.tail
		s.tail++
	}
	switch {
	case r.err != nil:
		if ctx.Err() != nil {
			return false
		}
		e.failures++
		e.retryAt = s.opts.Now().Add(s.opts.Backoff(e.failures))
		msg := s.recordError(r.key, r.err)
		if msg != e.lastErr {
			e.lastErr = msg
			attrs := []any{"unit", r.key, "error", msg}
			var se *slackapi.SlackError
			if errors.As(r.err, &se) {
				attrs = append(attrs, "code", se.Code)
			}
			s.opts.Log.Warn("sync unit failed; retrying with backoff until it succeeds", attrs...)
		}
	case r.done:
		delete(entries, r.key)
		return true
	default:
		e.failures, e.retryAt, e.lastErr = 0, time.Time{}, ""
	}
	if e.dropped {
		delete(entries, r.key)
	}
	return false
}

// plan merges every planner's units into entries. A unit already known by
// key keeps its object, failures, and backoff; its class, ring, and order
// follow the plan.
func (s *Scheduler) plan(ctx context.Context, entries map[string]*entry) error {
	var units []Unit
	for _, p := range s.opts.Planners {
		us, err := p(ctx)
		if err != nil {
			return err
		}
		units = append(units, us...)
	}
	seen := make(map[string]bool, len(units))
	for i, u := range units {
		key := u.Key()
		if seen[key] {
			continue
		}
		seen[key] = true
		var ring *Ring
		if r, ok := u.(Rotating); ok {
			ring = new(r.Ring())
		}
		if e, ok := entries[key]; ok {
			e.class, e.ring, e.order, e.dropped = u.Class(), ring, i, false
			continue
		}
		entries[key] = &entry{unit: u, class: u.Class(), ring: ring, order: i}
	}
	s.tail = len(units)
	for key, e := range entries {
		if seen[key] {
			continue
		}
		if e.running {
			e.dropped = true
		} else {
			delete(entries, key)
		}
	}
	return nil
}

// best is the ready unit of the highest class, first in plan order. A
// rotating unit is ready only in its class's lowest ring, counting running
// units and not those backing off.
func best(entries map[string]*entry, now time.Time) *entry {
	lowest := map[Class]int{}
	for _, e := range entries {
		if e.ring == nil || e.dropped || e.retryAt.After(now) {
			continue
		}
		if r, ok := lowest[e.class]; !ok || e.ring.Rank < r {
			lowest[e.class] = e.ring.Rank
		}
	}
	var out *entry
	for _, e := range entries {
		if e.running || e.dropped || e.retryAt.After(now) || e.ring != nil && e.ring.Rank > lowest[e.class] {
			continue
		}
		if out == nil || e.class < out.class || (e.class == out.class && e.order < out.order) {
			out = e
		}
	}
	return out
}

// before reports whether a is worked before b: a higher class, or a lower
// ring of the same class.
func before(a, b *entry) bool {
	if a.class != b.class {
		return a.class < b.class
	}
	return a.ring != nil && (b.ring == nil || a.ring.Rank < b.ring.Rank)
}

// nextRetry is the wait until the earliest backed-off unit is ready; 0 when
// none waits.
func nextRetry(entries map[string]*entry, now time.Time) time.Duration {
	var wait time.Duration
	for _, e := range entries {
		if e.running || e.dropped || !e.retryAt.After(now) {
			continue
		}
		if d := e.retryAt.Sub(now); wait == 0 || d < wait {
			wait = d
		}
	}
	return wait
}

func (s *Scheduler) publish(entries map[string]*entry) {
	pending := 0
	var first *entry
	for _, e := range entries {
		if e.dropped {
			continue
		}
		pending++
		if first == nil || before(e, first) {
			first = e
		}
	}
	phase, ring := "", ""
	if first != nil {
		phase = first.class.String()
		if first.ring != nil {
			ring = first.ring.Name
		}
	}
	s.mu.Lock()
	changed := s.snap.Phase != phase || s.snap.Ring != ring || !s.snap.Running
	s.snap.Running = true
	s.snap.Pending, s.snap.Phase, s.snap.Ring = pending, phase, ring
	s.mu.Unlock()
	if changed && s.opts.OnPhase != nil {
		s.opts.OnPhase(phase)
	}
}

func (s *Scheduler) stopped() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap.Running, s.snap.Phase, s.snap.Ring, s.snap.Pending = false, "", "", 0
}

// recordError keeps err as the last error and returns its redacted message.
func (s *Scheduler) recordError(unit string, err error) string {
	msg := slackapi.Redact(err.Error())
	s.mu.Lock()
	defer s.mu.Unlock()
	s.snap.LastError = &UnitError{Unit: unit, Message: msg, At: s.opts.Now()}
	return msg
}
