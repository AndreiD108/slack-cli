package sync

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// ringUnit is a fakeUnit in a ring.
type ringUnit struct {
	*fakeUnit
	ring Ring
}

func (u *ringUnit) Ring() Ring { return u.ring }

func ringed3(tr *trace, key string, rank, steps int) *ringUnit {
	return &ringUnit{fakeUnit: traced(tr, &fakeUnit{key: key, class: ClassHistory, steps: steps}), ring: Ring{Rank: rank, Name: key}}
}

// planUnfinished plans every unit with steps left, in the given order.
func planUnfinished(units ...*ringUnit) Planner {
	return func(context.Context) ([]Unit, error) {
		var out []Unit
		for _, u := range units {
			if u.taken.Load() < int32(u.steps) {
				out = append(out, u)
			}
		}
		return out, nil
	}
}

func TestRingRotatesAPageAtATimeThenStartsTheNextRank(t *testing.T) {
	tr := &trace{}
	a, b, c := ringed3(tr, "a", 0, 2), ringed3(tr, "b", 0, 3), ringed3(tr, "c", 0, 1)
	d := ringed3(tr, "d", 1, 1)
	s := NewScheduler(Options{Planners: []Planner{planUnfinished(d, a, b, c)}, Workers: 1})
	runSched(t, s, idle(s))
	assert.Equal(t, []string{"a#1", "b#1", "c#1", "a#2", "b#2", "b#3", "d#1"}, tr.get())
}

func TestRingHoldsTheNextRankWhileALowerUnitRuns(t *testing.T) {
	tr := &trace{}
	slow := func(context.Context, int) error { time.Sleep(5 * time.Millisecond); return nil }
	a := ringed3(tr, "a", 0, 3)
	a.onStep = func(ctx context.Context, n int) error {
		tr.add("a#" + string(rune('0'+n)))
		return slow(ctx, n)
	}
	b := ringed3(tr, "b", 1, 1)
	s := NewScheduler(Options{Planners: []Planner{planUnfinished(a, b)}, Workers: 2})
	runSched(t, s, idle(s))
	assert.Equal(t, []string{"a#1", "a#2", "a#3", "b#1"}, tr.get(), "the second worker waits instead of starting rank 1")
}

func TestRingSkipsAUnitBackingOff(t *testing.T) {
	tr := &trace{}
	flaky := ringed3(tr, "flaky", 0, 2)
	inner := flaky.onStep
	flaky.onStep = func(ctx context.Context, n int) error {
		if err := inner(ctx, n); err != nil {
			return err
		}
		if n == 1 {
			return errors.New("boom")
		}
		return nil
	}
	next := ringed3(tr, "next", 1, 1)
	s := NewScheduler(Options{
		Planners: []Planner{planUnfinished(flaky, next)}, Workers: 1,
		Backoff: func(int) time.Duration { return 50 * time.Millisecond },
	})
	runSched(t, s, idle(s))
	assert.Equal(t, []string{"flaky#1", "next#1", "flaky#2"}, tr.get(), "a failing unit does not hold back the later rings")
}

func TestSnapshotNamesTheLowestRing(t *testing.T) {
	release := make(chan struct{})
	block := func(ctx context.Context, _ int) error {
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}
	low := &ringUnit{fakeUnit: &fakeUnit{key: "low", class: ClassHistory, steps: 1, onStep: block}, ring: Ring{Rank: 2, Name: "30d dms"}}
	high := &ringUnit{fakeUnit: &fakeUnit{key: "high", class: ClassHistory, steps: 1}, ring: Ring{Rank: 3, Name: "30d channels"}}
	var phases []string
	s := NewScheduler(Options{Planners: []Planner{planUnfinished(high, low)}, OnPhase: func(p string) { phases = append(phases, p) }})
	runSched(t, s, func() bool {
		snap := s.Snapshot()
		return snap.Phase == "history" && snap.Ring == "30d dms"
	})
	close(release)
	assert.Equal(t, []string{"history"}, phases[:1])
}

func TestRingKeepsWorkingPastASlowUnit(t *testing.T) {
	tr := &trace{}
	release := make(chan struct{})
	a, b, c := ringed3(tr, "a", 0, 3), ringed3(tr, "b", 0, 1), ringed3(tr, "c", 0, 3)
	inner := b.onStep
	b.onStep = func(ctx context.Context, n int) error {
		if err := inner(ctx, n); err != nil {
			return err
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}
	s := NewScheduler(Options{Planners: []Planner{planUnfinished(a, b, c)}, Workers: 2})
	runSched(t, s, func() bool {
		if a.taken.Load() == 3 && c.taken.Load() == 3 {
			select {
			case <-release:
			default:
				close(release)
			}
		}
		return b.taken.Load() == 1 && idle(s)()
	})
	assert.ElementsMatch(t, []string{"a#1", "b#1", "c#1", "a#2", "c#2", "a#3", "c#3"}, tr.get(),
		"a and c finish while b's one page is held: the other worker keeps rotating the ring")
}
