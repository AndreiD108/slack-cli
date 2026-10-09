// Package daemon runs the long-lived slack-cli process that owns Slack
// communication and local state.
package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/session"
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
	defer func() { _ = ln.Release() }()

	sessions := session.New(ctx, session.Options{
		Auth: auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: paths.ConfigDir})),
		Log:  opts.Log,
	})
	defer sessions.Close()
	if _, err := sessions.Reload(ctx); err != nil {
		// Serve anyway: commands report the registry problem, and a reload
		// after the human fixes it recovers without a restart.
		opts.Log.Error("cannot load the login registry", "error", err)
	}

	mux := http.NewServeMux()
	lifecycle := &httpapi.Lifecycle{Version: opts.Version, Started: time.Now(), Reload: sessions.Reload}
	lifecycle.Routes(mux)
	if config.SmokeRoot(paths, os.Getenv) {
		httpapi.SmokeRoutes(mux, sessions)
		opts.Log.Info("smoke endpoints enabled")
	}

	opts.Log.Info("daemon listening", "socket", paths.Socket, "version", opts.Version, "protocol", ipc.Protocol)
	err = Serve(ctx, ln, httpapi.Handler(mux, opts.Version))
	opts.Log.Info("daemon stopped")
	return err
}
