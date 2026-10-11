package slackapi

import (
	"testing"

	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/stretchr/testify/require"
)

func TestPacedBackgroundRechecksSearchPriority(t *testing.T) {
	clock := newFakeClock(false)
	p := newPacer(clock, interval)
	g := new(foreground.Gate)
	require.NoError(t, p.wait(t.Context()))
	bg := startWait(g.Background(t.Context()), p)
	waitTimers(t, clock, 1)
	release := g.Begin(t.Context())
	defer release()
	clock.Advance(interval)
	requireBlocked(t, bg)
	requireReleased(t, startWait(t.Context(), p))
	release()
	clock.Advance(interval)
	requireReleased(t, bg)
}
