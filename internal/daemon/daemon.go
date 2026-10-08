// Package daemon runs the long-lived slack-cli process that owns Slack
// communication and local state.
package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/ipc"
)

// Options configure one daemon process.
type Options struct {
	Version string
	Log     *slog.Logger
}

// Run binds the socket from config, serves until ctx is canceled, then shuts
// down and returns nil.
func Run(ctx context.Context, opts Options) error {
	paths, err := config.Resolve()
	if err != nil {
		return err
	}
	ln, err := ipc.Listen(paths.Socket)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Close() }()

	mux := http.NewServeMux()
	lifecycle := &httpapi.Lifecycle{Version: opts.Version, Started: time.Now(), Reload: reloadRegistry}
	lifecycle.Routes(mux)

	opts.Log.Info("daemon listening", "socket", paths.Socket, "version", opts.Version, "protocol", ipc.Protocol)
	err = Serve(ctx, ln, httpapi.Handler(mux, opts.Version))
	opts.Log.Info("daemon stopped")
	return err
}

// reloadRegistry has no registry to read yet; generation stays zero.
func reloadRegistry(context.Context) (uint64, error) { return 0, nil }
