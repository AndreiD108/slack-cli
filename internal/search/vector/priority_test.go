package vector

import (
	"context"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBackgroundVectorWorkYieldsWithoutPausingDenseQueries(t *testing.T) {
	f := newFixture(t)
	f.chunk("T1", "C1", "joined", "release update", "h1")
	f.settle()
	f.chunk("T1", "C1", "joined", "next release", "h2")
	g := new(foreground.Gate)
	release := g.Begin(t.Context())
	defer release()
	ctx, cancel := context.WithCancel(g.Background(t.Context()))
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := f.addon.step(ctx); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("background step ran during search: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	_, err := f.addon.Dense(t.Context(), Query{TeamID: "T1", Text: "release", Tiers: []string{"joined"}, Limit: 10})
	require.NoError(t, err)
	assert.Positive(t, f.backlog())
	cancel()
	select {
	case err := <-done:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("background step did not stop")
	}
	release()
	f.settle()
	assert.Zero(t, f.backlog())
}
