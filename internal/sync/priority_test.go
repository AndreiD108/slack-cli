package sync

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/foreground"
)

func TestSearchPauseStillProcessesFinishedSteps(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := new(foreground.Gate)
		ctx, cancel := context.WithCancel(g.Background(t.Context()))
		defer cancel()
		finish := make(chan struct{})
		started := make(chan struct{})
		u := &fakeUnit{key: "history", steps: 1, onStep: func(context.Context, int) error { close(started); <-finish; return nil }}
		plans := 0
		s := NewScheduler(Options{Workers: 1, Planners: []Planner{func(context.Context) ([]Unit, error) {
			plans++
			if u.taken.Load() > 0 {
				return nil, nil
			}
			return []Unit{u}, nil
		}}})
		done := make(chan error, 1)
		go func() { done <- s.Run(ctx) }()
		<-started
		release := g.Begin(t.Context())
		close(finish)
		synctest.Wait()
		assert.Zero(t, s.Snapshot().Pending, "completion processed without waiting for search")
		assert.Equal(t, 1, plans, "no new plan while paused")
		release()
		synctest.Wait()
		assert.Equal(t, 2, plans)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

func TestSearchPausesAllLoginSchedulersAndCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := new(foreground.Gate)
		release := g.Begin(t.Context())
		defer release()
		ctx, cancel := context.WithCancel(g.Background(t.Context()))
		defer cancel()
		plans := 0
		done := make(chan error, 2)
		for range 2 {
			s := NewScheduler(Options{Planners: []Planner{func(context.Context) ([]Unit, error) { plans++; return nil, nil }}})
			go func() { done <- s.Run(ctx) }()
		}
		synctest.Wait()
		assert.Zero(t, plans)
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
		require.ErrorIs(t, <-done, context.Canceled)
	})
}
