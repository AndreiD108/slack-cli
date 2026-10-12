package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/output"
)

type stoppingKey struct{}

// WithStopping attaches the server's stopping context to a request base
// context; Streaming routes end when it is canceled.
func WithStopping(base, stopping context.Context) context.Context {
	return context.WithValue(base, stoppingKey{}, stopping)
}

// Streaming wraps a long-lived route so its request context also ends when
// the daemon starts shutting down or a purge closes the Window. Finite
// routes are not wrapped: shutdown and the window let them finish.
func Streaming(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithCancelCause(r.Context())
		defer cancel(nil)
		if stopping, ok := r.Context().Value(stoppingKey{}).(context.Context); ok {
			stop := context.AfterFunc(stopping, func() { cancel(errShutdown) })
			defer stop()
		}
		if ending, ok := r.Context().Value(windowKey{}).(context.Context); ok {
			stop := context.AfterFunc(ending, func() { cancel(errPurging) })
			defer stop()
		}
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

var errShutdown = errors.New("daemon shutting down")

// ShuttingDown reports whether a Streaming route's context ended because
// the daemon is stopping, not because the client left; the connection still
// takes a final record then.
func ShuttingDown(ctx context.Context) bool { return errors.Is(context.Cause(ctx), errShutdown) }

// NDJSON starts a 200 NDJSON reply and returns a writer that flushes each
// record to the client as it is written.
func NDJSON(w http.ResponseWriter) *output.StreamWriter {
	w.Header().Set("Content-Type", wire.ContentTypeNDJSON)
	w.WriteHeader(http.StatusOK)
	fw := flushWriter{ResponseWriter: w, rc: http.NewResponseController(w)}
	_ = fw.Flush()
	return output.NewStreamWriter(fw)
}

type flushWriter struct {
	http.ResponseWriter
	rc *http.ResponseController
}

func (f flushWriter) Flush() error { return f.rc.Flush() }
