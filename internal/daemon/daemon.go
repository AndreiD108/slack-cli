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
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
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

	// Opened under the socket lock, so only one daemon ever writes it. A stop
	// during the open lets it finish; Serve then returns at once.
	db, err := store.Open(context.WithoutCancel(ctx), store.Options{Dir: paths.DataDir})
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	sessions := session.New(ctx, session.Options{
		Auth:  auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: paths.ConfigDir})),
		Store: db,
		Log:   opts.Log,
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
	workspaces := &httpapi.Workspaces{Purge: func(ctx context.Context, login string) (wire.WorkspacePurge, error) {
		p, err := sessions.PurgeWorkspace(ctx, login)
		return wire.WorkspacePurge{
			Login: p.Login, TeamID: p.TeamID, Workspace: p.Workspace, Deleted: p.Deleted, Revision: p.Revision,
		}, err
	}}
	workspaces.Routes(mux)
	if config.SmokeRoot(paths, os.Getenv) {
		httpapi.SmokeRoutes(mux, sessions)
		opts.Log.Info("smoke endpoints enabled")
	}

	opts.Log.Info("daemon listening", "socket", paths.Socket, "version", opts.Version, "protocol", ipc.Protocol)
	err = Serve(ctx, ln, httpapi.Handler(mux, opts.Version))
	opts.Log.Info("daemon stopped")
	return err
}
