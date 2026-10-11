package foreground

import (
	"context"
	"testing"
	"testing/synctest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOverlappingSearchesReleaseOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := new(Gate)
		bg := g.Background(t.Context())
		first := g.Begin(t.Context())
		secondCtx, cancel := context.WithCancel(t.Context())
		second := g.Begin(secondCtx)
		done := make(chan error, 1)
		go func() { done <- Wait(bg) }()
		synctest.Wait()
		require.Empty(t, done)
		require.NoError(t, Wait(t.Context()), "unmarked work remains admitted")
		first()
		first()
		synctest.Wait()
		require.Empty(t, done, "the other search still holds priority")
		cancel()
		synctest.Wait()
		require.NoError(t, <-done)
		second()
		assert.Nil(t, Paused(bg))
		third := g.Begin(t.Context())
		assert.NotNil(t, Paused(bg))
		third()
		require.NoError(t, Wait(bg))
	})
}

func TestCanceledBackgroundDoesNotWaitForSearch(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := new(Gate)
		release := g.Begin(t.Context())
		defer release()
		ctx, cancel := context.WithCancel(g.Background(t.Context()))
		done := make(chan error, 1)
		go func() { done <- Wait(ctx) }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		require.ErrorIs(t, <-done, context.Canceled)
		assert.NotNil(t, Paused(ctx))
	})
}
