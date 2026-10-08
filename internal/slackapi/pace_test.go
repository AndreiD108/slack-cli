package slackapi

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const interval = DefaultInterval

// startWait runs p.wait in a goroutine and reports its result.
func startWait(ctx context.Context, p *pacer) <-chan error {
	done := make(chan error, 1)
	go func() { done <- p.wait(ctx) }()
	return done
}

func requireBlocked(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("waiter returned early: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
}

func requireReleased(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("waiter still blocked")
	}
}

// waitTimers blocks until n goroutines sleep on the clock.
func waitTimers(t *testing.T, clock *fakeClock, n int) {
	t.Helper()
	require.Eventually(t, func() bool { return clock.pending() == n }, 2*time.Second, time.Millisecond)
}

func TestPaceSpacesStartsByInterval(t *testing.T) {
	clock := newFakeClock(true)
	p := newPacer(clock, interval)
	start := clock.Now()
	for range 3 {
		require.NoError(t, p.wait(t.Context()))
	}
	assert.Equal(t, []time.Duration{interval, interval}, clock.sleeps())
	assert.Equal(t, start.Add(2*interval), clock.Now())
}

func TestPaceFirstRequestDoesNotWait(t *testing.T) {
	clock := newFakeClock(true)
	require.NoError(t, newPacer(clock, interval).wait(t.Context()))
	assert.Empty(t, clock.sleeps())
}

func TestPacePushDelaysWaitersAlreadyAsleep(t *testing.T) {
	clock := newFakeClock(false)
	p := newPacer(clock, interval)
	require.NoError(t, p.wait(t.Context()))

	b := startWait(t.Context(), p)
	c := startWait(t.Context(), p)
	waitTimers(t, clock, 2)

	p.push(10 * time.Second) // a 429 seen by another caller
	clock.Advance(interval)
	waitTimers(t, clock, 2) // both woke, re-read the pushed deadline, slept again
	requireBlocked(t, b)
	requireBlocked(t, c)

	clock.Advance(10*time.Second - interval)
	second := c
	select {
	case err := <-b:
		require.NoError(t, err)
	case err := <-c:
		require.NoError(t, err)
		second = b
	case <-time.After(2 * time.Second):
		t.Fatal("no waiter released at the pushed deadline")
	}
	waitTimers(t, clock, 1)
	requireBlocked(t, second)
	clock.Advance(interval)
	requireReleased(t, second)
}

func TestPacePushNeverShrinks(t *testing.T) {
	clock := newFakeClock(true)
	p := newPacer(clock, interval)
	start := clock.Now()
	p.push(10 * time.Second)
	p.push(2 * time.Second)
	require.NoError(t, p.wait(t.Context()))
	assert.Equal(t, start.Add(10*time.Second), clock.Now())
}

func TestPaceCanceledWaiterReleasesItsSlot(t *testing.T) {
	clock := newFakeClock(false)
	p := newPacer(clock, interval)
	require.NoError(t, p.wait(t.Context()))

	ctx, cancel := context.WithCancel(t.Context())
	b := startWait(ctx, p)
	waitTimers(t, clock, 1)
	cancel()
	select {
	case err := <-b:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(2 * time.Second):
		t.Fatal("canceled waiter still blocked")
	}

	c := startWait(t.Context(), p)
	clock.Advance(interval) // the slot b would have taken
	requireReleased(t, c)
}

func TestPaceCanceledContextNeverClaims(t *testing.T) {
	clock := newFakeClock(true)
	p := newPacer(clock, interval)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	require.ErrorIs(t, p.wait(ctx), context.Canceled)
	require.NoError(t, p.wait(t.Context()))
	assert.Empty(t, clock.sleeps(), "the canceled call must not consume the first slot")
}
