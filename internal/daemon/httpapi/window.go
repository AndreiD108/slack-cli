package httpapi

import (
	"context"
	"errors"
	"net/http"
	"sync"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Window is the daemon's maintenance window. While closed it refuses every
// route but health and sync status, and Streaming routes admitted before
// end. Its zero value is open.
type Window struct {
	mu       sync.Mutex
	closed   bool
	inflight int
	idle     chan struct{} // closed when inflight reaches 0 while closed
	ending   context.Context
	end      context.CancelCauseFunc
}

var errPurging = errors.New("archive purge in progress")

type windowKey struct{}

// openRoutes never wait; uncounted ones are refused while closed but not
// drained (the purge route closes the window itself).
var (
	openRoutes = map[string]bool{"GET " + wire.PathHealth: true, "GET " + wire.PathSyncStatus: true}
	uncounted  = map[string]bool{"POST " + wire.PathSyncPurge: true}
)

// Purging is the failure a closed window answers with.
func Purging() error {
	return failure.New(failure.Daemon, "archive purge in progress", "retry in 30 seconds")
}

// Admit wraps every route with the window.
func (w *Window) Admit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		route := r.Method + " " + r.URL.Path
		if openRoutes[route] {
			next.ServeHTTP(rw, r)
			return
		}
		w.mu.Lock()
		if w.closed {
			w.mu.Unlock()
			wire.WriteError(rw, Purging())
			return
		}
		if uncounted[route] {
			w.mu.Unlock()
			next.ServeHTTP(rw, r)
			return
		}
		w.inflight++
		ending := w.endingLocked()
		w.mu.Unlock()
		defer w.leave()
		next.ServeHTTP(rw, r.WithContext(context.WithValue(r.Context(), windowKey{}, ending)))
	})
}

func (w *Window) endingLocked() context.Context {
	if w.ending == nil {
		w.ending, w.end = context.WithCancelCause(context.Background())
	}
	return w.ending
}

func (w *Window) leave() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.inflight--
	if w.inflight == 0 && w.idle != nil {
		close(w.idle)
		w.idle = nil
	}
}

// Close refuses new requests and ends admitted streams; false when already
// closed. Drain then waits for the admitted requests.
func (w *Window) Close() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed {
		return false
	}
	w.closed = true
	if w.end != nil {
		w.end(errPurging)
		w.ending, w.end = nil, nil
	}
	return true
}

// Drain waits until every request admitted before Close has finished:
// reads, searches, and mutations complete; streams end.
func (w *Window) Drain() {
	w.mu.Lock()
	if w.inflight == 0 {
		w.mu.Unlock()
		return
	}
	if w.idle == nil {
		w.idle = make(chan struct{})
	}
	idle := w.idle
	w.mu.Unlock()
	<-idle
}

// Open admits requests again.
func (w *Window) Open() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.closed = false
}

// Closed reports whether a purge holds the window.
func (w *Window) Closed() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.closed
}

// Purged reports whether a Streaming route's context ended because a purge
// closed the window; the stream still takes a final record then.
func Purged(ctx context.Context) bool { return errors.Is(context.Cause(ctx), errPurging) }
