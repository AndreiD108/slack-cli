package daemon

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

// shutdownGrace bounds how long finite requests may run after shutdown starts.
const shutdownGrace = 10 * time.Second

// Serve answers HTTP on ln until ctx ends. Shutdown ends streaming routes at
// once, lets finite requests finish within shutdownGrace, then closes ln.
func Serve(ctx context.Context, ln net.Listener, h http.Handler) error {
	stopping, stop := context.WithCancel(context.Background())
	defer stop()
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return httpapi.WithStopping(context.Background(), stopping)
		},
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return failure.Wrap(failure.Daemon, "daemon stopped accepting connections",
			"start the daemon again; if it repeats, report it with this error", err).
			WithDetails(map[string]any{"cause": err.Error()})
	case <-ctx.Done():
	}

	stop()
	graceCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	if err := srv.Shutdown(graceCtx); err != nil {
		_ = srv.Close()
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return failure.From(err)
	}
	return nil
}
