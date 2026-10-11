package slackapi

import (
	"context"
	"sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/foreground"
)

// DefaultInterval is the minimum spacing between request starts for one login.
const DefaultInterval = 1250 * time.Millisecond

// Clock is the time source for pacing and backoff; tests substitute a fake.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

type realClock struct{}

func (realClock) Now() time.Time                         { return time.Now() }
func (realClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

// pacer is one login's shared clock. Waiters hold no reservation while they
// sleep: each wake re-reads the deadline, so a push made while others sleep
// delays them too, and a canceled waiter leaves nothing behind.
type pacer struct {
	mu       sync.Mutex
	clock    Clock
	interval time.Duration
	next     time.Time
}

func newPacer(clock Clock, interval time.Duration) *pacer {
	return &pacer{clock: clock, interval: interval}
}

// wait blocks until the caller may start a request, then claims that start.
func (p *pacer) wait(ctx context.Context) error {
	for {
		if err := foreground.Wait(ctx); err != nil {
			return err
		}
		p.mu.Lock()
		now := p.clock.Now()
		if !now.Before(p.next) {
			p.next = now.Add(p.interval)
			p.mu.Unlock()
			return nil
		}
		d := p.next.Sub(now)
		p.mu.Unlock()
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.clock.After(d):
		}
	}
}

// push moves the next start to at least now+d; it never moves it earlier.
func (p *pacer) push(d time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if until := p.clock.Now().Add(d); until.After(p.next) {
		p.next = until
	}
}

// sleep waits d on the clock or until ctx ends.
func sleep(ctx context.Context, clock Clock, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-clock.After(d):
		return nil
	}
}
