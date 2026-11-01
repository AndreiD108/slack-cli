package sync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	stdsync "sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// fakeUnit runs steps steps; onStep runs inside each step.
type fakeUnit struct {
	key    string
	class  Class
	steps  int
	onStep func(ctx context.Context, n int) error
	taken  atomic.Int32
}

func (u *fakeUnit) Key() string  { return u.key }
func (u *fakeUnit) Class() Class { return u.class }

func (u *fakeUnit) Step(ctx context.Context) (bool, error) {
	n := int(u.taken.Add(1))
	if u.onStep != nil {
		if err := u.onStep(ctx, n); err != nil {
			return false, err
		}
	}
	return n >= u.steps, nil
}

// trace records step order across goroutines.
type trace struct {
	mu    stdsync.Mutex
	steps []string
}

func (tr *trace) add(s string) {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	tr.steps = append(tr.steps, s)
}

func (tr *trace) get() []string {
	tr.mu.Lock()
	defer tr.mu.Unlock()
	return append([]string(nil), tr.steps...)
}

func traced(tr *trace, u *fakeUnit) *fakeUnit {
	inner := u.onStep
	u.onStep = func(ctx context.Context, n int) error {
		tr.add(fmt.Sprintf("%s#%d", u.key, n))
		if inner != nil {
			return inner(ctx, n)
		}
		return nil
	}
	return u
}

// runSched runs s until cond holds, then stops it and waits for Run.
func runSched(t *testing.T, s *Scheduler, cond func() bool) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	assert.Eventually(t, cond, 30*time.Second, time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
}

func idle(s *Scheduler) func() bool {
	return func() bool {
		snap := s.Snapshot()
		return snap.Running && snap.Pending == 0
	}
}

func TestSchedulerRunsClassesInOrder(t *testing.T) {
	tr := &trace{}
	units := []Unit{
		traced(tr, &fakeUnit{key: "refresh", class: ClassRefresh, steps: 1}),
		traced(tr, &fakeUnit{key: "full", class: ClassHistory, steps: 2}),
		traced(tr, &fakeUnit{key: "window-b", class: ClassRepair, steps: 1}),
		traced(tr, &fakeUnit{key: "window-a", class: ClassRepair, steps: 1}),
		traced(tr, &fakeUnit{key: "boot", class: ClassBootstrap, steps: 2}),
	}
	var finished stdsync.Map
	for _, u := range units {
		f := u.(*fakeUnit)
		inner := f.onStep
		f.onStep = func(ctx context.Context, n int) error {
			if n >= f.steps {
				finished.Store(f.key, true)
			}
			return inner(ctx, n)
		}
	}
	plan := func(context.Context) ([]Unit, error) {
		var out []Unit
		for _, u := range units {
			if _, ok := finished.Load(u.Key()); !ok {
				out = append(out, u)
			}
		}
		return out, nil
	}
	s := NewScheduler(Options{Planners: []Planner{plan}, Workers: 1})
	runSched(t, s, idle(s))
	assert.Equal(t, []string{"boot#1", "boot#2", "window-b#1", "window-a#1", "full#1", "full#2", "refresh#1"}, tr.get())
}

func TestSchedulerPreemptsBetweenPages(t *testing.T) {
	tr := &trace{}
	var urgent atomic.Bool
	var s *Scheduler
	full := traced(tr, &fakeUnit{key: "full", class: ClassHistory, steps: 4, onStep: func(_ context.Context, n int) error {
		if n == 2 {
			urgent.Store(true)
			s.Replan()
		}
		return nil
	}})
	window := traced(tr, &fakeUnit{key: "window", class: ClassRepair, steps: 2})
	plan := func(context.Context) ([]Unit, error) {
		var out []Unit
		if urgent.Load() && window.taken.Load() < 2 {
			out = append(out, window)
		}
		if full.taken.Load() < 4 {
			out = append(out, full)
		}
		return out, nil
	}
	s = NewScheduler(Options{Planners: []Planner{plan}, Workers: 1})
	runSched(t, s, func() bool { return full.taken.Load() == 4 && idle(s)() })
	assert.Equal(t, []string{"full#1", "full#2", "window#1", "window#2", "full#3", "full#4"}, tr.get())
}

func TestSchedulerReplansOnChange(t *testing.T) {
	var mu stdsync.Mutex
	ch := make(chan struct{})
	changed := func() <-chan struct{} {
		mu.Lock()
		defer mu.Unlock()
		return ch
	}
	fire := func() {
		mu.Lock()
		defer mu.Unlock()
		close(ch)
		ch = make(chan struct{})
	}
	var planned atomic.Int32
	var extra atomic.Bool
	u := &fakeUnit{key: "late", class: ClassRepair, steps: 1}
	plan := func(context.Context) ([]Unit, error) {
		planned.Add(1)
		if extra.Load() && u.taken.Load() == 0 {
			return []Unit{u}, nil
		}
		return nil, nil
	}
	s := NewScheduler(Options{Planners: []Planner{plan}, Changed: changed})
	runSched(t, s, func() bool {
		if planned.Load() == 1 && !extra.Load() {
			extra.Store(true)
			fire()
		}
		return u.taken.Load() == 1
	})
}

func TestSchedulerBoundsWorkers(t *testing.T) {
	var inFlight, peak atomic.Int32
	release := make(chan struct{})
	block := func(ctx context.Context, _ int) error {
		n := inFlight.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		inFlight.Add(-1)
		return nil
	}
	var units []Unit
	for i := range 5 {
		units = append(units, &fakeUnit{key: fmt.Sprint(i), class: ClassHistory, steps: 1, onStep: block})
	}
	s := NewScheduler(Options{Planners: []Planner{func(context.Context) ([]Unit, error) { return units, nil }}})
	runSched(t, s, func() bool { return inFlight.Load() == 2 })
	close(release)
	assert.Equal(t, int32(2), peak.Load())
}

func TestSchedulerBacksOffFailingUnit(t *testing.T) {
	tr := &trace{}
	flaky := traced(tr, &fakeUnit{key: "flaky", class: ClassRepair, steps: 2, onStep: func(_ context.Context, n int) error {
		if n == 1 {
			return errors.New("boom")
		}
		return nil
	}})
	other := traced(tr, &fakeUnit{key: "other", class: ClassHistory, steps: 1})
	plan := func(context.Context) ([]Unit, error) {
		var out []Unit
		for _, u := range []*fakeUnit{flaky, other} {
			if u.taken.Load() < int32(u.steps) {
				out = append(out, u)
			}
		}
		return out, nil
	}
	s := NewScheduler(Options{
		Planners: []Planner{plan}, Workers: 1,
		Backoff: func(int) time.Duration { return 50 * time.Millisecond },
	})
	runSched(t, s, idle(s))
	assert.Equal(t, []string{"flaky#1", "other#1", "flaky#2"}, tr.get(), "a lower class runs while the failed unit waits")
	last := s.Snapshot().LastError
	require.NotNil(t, last)
	assert.Equal(t, "flaky", last.Unit)
	assert.Equal(t, "boom", last.Message)
}

func TestSchedulerRetriesFailedPlan(t *testing.T) {
	var calls atomic.Int32
	u := &fakeUnit{key: "u", class: ClassHistory, steps: 1}
	plan := func(context.Context) ([]Unit, error) {
		if calls.Add(1) == 1 {
			return nil, errors.New("db busy")
		}
		if u.taken.Load() == 0 {
			return []Unit{u}, nil
		}
		return nil, nil
	}
	s := NewScheduler(Options{Planners: []Planner{plan}, Backoff: func(int) time.Duration { return 10 * time.Millisecond }})
	runSched(t, s, func() bool { return u.taken.Load() == 1 })
	require.NotNil(t, s.Snapshot().LastError)
	assert.Equal(t, "plan", s.Snapshot().LastError.Unit)
}

func TestSchedulerKeepsRunningUnitAcrossReplan(t *testing.T) {
	release := make(chan struct{})
	var s *Scheduler
	first := &fakeUnit{key: "k", class: ClassRepair, steps: 2}
	first.onStep = func(ctx context.Context, n int) error {
		if n == 1 {
			s.Replan()
			select {
			case <-release:
			case <-ctx.Done():
			}
		}
		return nil
	}
	plan := func(context.Context) ([]Unit, error) {
		switch {
		case first.taken.Load() == 0:
			return []Unit{first}, nil
		case first.taken.Load() < 2:
			return []Unit{&fakeUnit{key: "k", class: ClassHistory, steps: 1}}, nil
		}
		return nil, nil
	}
	s = NewScheduler(Options{Planners: []Planner{plan}})
	runSched(t, s, func() bool {
		if s.Snapshot().Phase == "history" {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		return first.taken.Load() == 2 && idle(s)()
	})
}

func TestSchedulerDropsUnitGoneFromPlan(t *testing.T) {
	release := make(chan struct{})
	var gone atomic.Bool
	var s *Scheduler
	u := &fakeUnit{key: "u", class: ClassHistory, steps: 10}
	u.onStep = func(ctx context.Context, _ int) error {
		gone.Store(true)
		s.Replan()
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}
	plan := func(context.Context) ([]Unit, error) {
		if gone.Load() {
			return nil, nil
		}
		return []Unit{u}, nil
	}
	s = NewScheduler(Options{Planners: []Planner{plan}})
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	require.Eventually(t, func() bool { return gone.Load() && s.Snapshot().Pending == 0 }, 5*time.Second, time.Millisecond)
	close(release)
	time.Sleep(50 * time.Millisecond)
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	assert.Equal(t, int32(1), u.taken.Load(), "a dropped unit finishes its step and never steps again")
}

func TestDefaultBackoff(t *testing.T) {
	assert.Equal(t, 5*time.Second, DefaultBackoff(1))
	assert.Equal(t, 10*time.Second, DefaultBackoff(2))
	assert.Equal(t, 10*time.Minute, DefaultBackoff(50))
}

func TestSchedulerLogsFailureOncePerStreak(t *testing.T) {
	var buf bytes.Buffer
	var mu stdsync.Mutex
	log := slog.New(slog.NewTextHandler(&lockedBuf{buf: &buf, mu: &mu}, nil))
	errs := []error{
		&slackapi.SlackError{Method: "conversations.history", Code: "ratelimited"},
		&slackapi.SlackError{Method: "conversations.history", Code: "ratelimited"},
		errors.New("dial tcp: token xoxc-secret-1234 refused"),
		nil,
		errors.New("dial tcp: token xoxc-secret-1234 refused"),
		nil,
	}
	unit := &fakeUnit{key: "history/C1", class: ClassRepair, steps: len(errs), onStep: func(_ context.Context, n int) error {
		return errs[n-1]
	}}
	plan := func(context.Context) ([]Unit, error) {
		if unit.taken.Load() < int32(unit.steps) {
			return []Unit{unit}, nil
		}
		return nil, nil
	}
	var phases []string
	s := NewScheduler(Options{
		Planners: []Planner{plan}, Workers: 1, Log: log,
		Backoff: func(int) time.Duration { return time.Millisecond },
		OnPhase: func(p string) { phases = append(phases, p) },
	})
	runSched(t, s, idle(s))
	mu.Lock()
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	mu.Unlock()
	require.Len(t, lines, 3, "one line per failure streak or changed error; a success ends the streak:\n%s", strings.Join(lines, "\n"))
	assert.Contains(t, lines[0], `unit=history/C1 error="slackapi: conversations.history: slack error ratelimited" code=ratelimited`)
	assert.Contains(t, lines[1], `error="dial tcp: token xox?-[redacted] refused"`)
	assert.NotContains(t, lines[1], "code=")
	assert.Contains(t, lines[2], `error="dial tcp: token xox?-[redacted] refused"`)
	assert.Equal(t, "dial tcp: token xox?-[redacted] refused", s.Snapshot().LastError.Message)
	assert.Equal(t, "token xox?-[redacted]", s.recordError("u", errors.New("token xoxc-secret-1234")), "the snapshot keeps the redacted message")
	assert.Equal(t, []string{"repair", ""}, phases, "the phase hook fires on change only")
}

type lockedBuf struct {
	buf *bytes.Buffer
	mu  *stdsync.Mutex
}

func (w *lockedBuf) Write(b []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(b)
}
