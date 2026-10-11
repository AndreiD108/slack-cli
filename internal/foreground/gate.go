// Package foreground lets background work yield to active searches.
package foreground

import (
	"context"
	"sync"
)

// Gate coordinates one daemon's searches and background workers. Its zero value is ready.
type Gate struct {
	mu      sync.Mutex
	active  int
	resumed chan struct{}
}

type backgroundKey struct{}

// Background marks work that must yield at admission points. Live events and
// foreground mutations must keep their original context.
func (g *Gate) Background(ctx context.Context) context.Context {
	if g == nil {
		return ctx
	}
	return context.WithValue(ctx, backgroundKey{}, g)
}

// Begin pauses new background work without waiting for admitted work to finish.
// The returned function releases priority once; cancellation also releases it.
func (g *Gate) Begin(ctx context.Context) func() {
	if g == nil {
		return func() {}
	}
	g.mu.Lock()
	if g.active == 0 {
		g.resumed = make(chan struct{})
	}
	g.active++
	g.mu.Unlock()
	release := sync.OnceFunc(func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.active--
		if g.active == 0 {
			close(g.resumed)
		}
	})
	stop := context.AfterFunc(ctx, release)
	return func() { stop(); release() }
}

// Paused returns a resume signal for background work, or nil when work may start.
// A resumed worker must check again: another search may have started meanwhile.
func Paused(ctx context.Context) <-chan struct{} {
	g, _ := ctx.Value(backgroundKey{}).(*Gate)
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.active == 0 {
		return nil
	}
	return g.resumed
}

// Wait admits a background step. Already-admitted work may finish while searches
// run. Call only outside transactions and without holding a resource lock.
func Wait(ctx context.Context) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		resumed := Paused(ctx)
		if resumed == nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-resumed:
		}
	}
}
