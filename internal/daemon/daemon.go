// Package daemon runs the long-lived slack-cli process that owns Slack
// communication and local state.
package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon/httpapi"
	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/mutate"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/search"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
	slacksync "github.com/AndreiD108/slack-cli/internal/sync"
)

// smokeFrames is how many raw feed frames a smoke-root daemon keeps.
const smokeFrames = 500

// Options configure one daemon process.
type Options struct {
	Version string
	Log     *slog.Logger
	// NewClient builds each login's Slack client; tests point it at a fake.
	// Default slackapi.New.
	NewClient func(slackapi.Options) *slackapi.Client
	// Bus carries applied changes to watchers; tests pass one to observe
	// it. Default bus.New().
	Bus *bus.Bus
}

// Run binds the socket from config, serves until ctx is canceled, then shuts
// down and returns nil.
func Run(ctx context.Context, opts Options) error {
	paths, err := config.Resolve()
	if err != nil {
		return err
	}
	uploadLimit, err := config.UploadLimit()
	if err != nil {
		return err
	}
	ln, err := ipc.Listen(paths.Socket)
	if err != nil {
		return err
	}
	defer func() { _ = ln.Release() }()

	// Opened under the socket lock, so only one daemon ever writes it. A stop
	// during the open or the attempt sweep lets them finish; Serve then
	// returns at once.
	db, err := store.Open(context.WithoutCancel(ctx), store.Options{Dir: paths.DataDir, Log: opts.Log})
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	if err := db.Write(context.WithoutCancel(ctx), func(tx *store.Tx) error {
		n, err := attempts.UncertainOpenAttempts(tx)
		if n > 0 {
			opts.Log.Warn("mutation attempts left open by the last run are now uncertain", "count", n)
		}
		return err
	}); err != nil {
		return err
	}
	priority := new(foreground.Gate)
	indexer := &worker{base: priority.Background(ctx), run: func(ctx context.Context) { index.New(db, opts.Log).Run(ctx) }}
	indexer.start()
	defer indexer.stop()
	addon := vector.New(config.VectorSettings(), db, opts.Log)
	addonCtx, stopAddon := context.WithCancel(priority.Background(ctx))
	addonDone := make(chan struct{})
	go func() {
		defer close(addonDone)
		addon.Run(addonCtx)
	}()
	defer func() { stopAddon(); <-addonDone }()

	sessions := session.New(ctx, session.Options{
		Auth:      auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: paths.ConfigDir})),
		Store:     db,
		Log:       opts.Log,
		NewClient: opts.NewClient,
	})
	defer sessions.Close()
	events := opts.Bus
	if events == nil {
		events = bus.New()
	}
	smoke := config.SmokeRoot(paths, os.Getenv)
	handlers := apply.Slack()
	personal.Register(handlers)
	applier := apply.New(db, events, handlers)
	syncOpts := slacksync.SyncerOptions{Store: db, Log: opts.Log, Applier: applier, Bus: events, Priority: priority}
	if smoke {
		syncOpts.KeepFrames = smokeFrames
	}
	syncer := slacksync.NewSyncer(syncOpts)
	sessions.Register("sync", syncer.Service)
	window := new(httpapi.Window)
	purges := &purger{
		db: db, sessions: sessions, window: window, priority: priority, index: indexer, log: opts.Log,
		wait: purgeReplyWait, results: map[string]wire.SyncPurge{},
	}
	defer purges.Wait()

	mux := http.NewServeMux()
	// A reload re-plans every running crawl: a changed sync setting (the
	// history floor, the rescan period) applies at once, not at the next event.
	reload := func(ctx context.Context) (uint64, error) {
		revision, err := sessions.Reload(ctx)
		if err == nil {
			syncer.Replan()
		}
		return revision, err
	}
	lifecycle := &httpapi.Lifecycle{
		Version: opts.Version, Started: time.Now(), Reload: reload, Vector: addon.Health, Purging: window.Closed,
	}
	lifecycle.Routes(mux)
	workspaces := &httpapi.Workspaces{Purge: func(ctx context.Context, login string) (wire.WorkspacePurge, error) {
		p, err := sessions.PurgeWorkspace(ctx, login)
		return wire.WorkspacePurge{
			Login: p.Login, TeamID: p.TeamID, Workspace: p.Workspace, Deleted: p.Deleted, Revision: p.Revision,
		}, err
	}}
	workspaces.Routes(mux)
	syncRoutes := &httpapi.Sync{Consented: sessions.Consented, Purge: purges.Purge, Status: func(ctx context.Context, login string) (wire.SyncStatus, error) {
		logins := sessions.Logins()
		if login != "" {
			logins = slices.DeleteFunc(logins, func(rt *session.Runtime) bool { return rt.Name() != login })
		}
		if len(logins) == 0 {
			// No such login, none at all, or an unreadable registry.
			if _, err := sessions.Login(login); err != nil {
				return wire.SyncStatus{}, err
			}
		}
		s, err := syncer.Status(ctx, logins)
		if err == nil {
			purges.Status(&s)
		}
		return s, err
	}}
	syncRoutes.Routes(mux)
	reader := &reads.Reader{Store: db}
	scope := func(rt *session.Runtime) reads.Scope {
		st := syncer.ReadState(rt)
		s := reads.Scope{
			Login: rt.Name(), UserID: rt.UserID(), TeamID: rt.TeamID(), Workspace: rt.Workspace(), FeedLive: st.FeedLive,
			ListedAt: st.ListedAt, UsersListedAt: st.UsersListedAt, Refreshed: st.Refreshed, History: rt.History(),
		}
		switch {
		case rt.Expired() != nil:
			s.SyncOff = wire.ReasonLoginExpired
		case !rt.SyncEnabled():
			s.SyncOff = wire.ReasonSyncDisabled
		}
		return s
	}
	searcher := &search.Searcher{Reads: reader, Priority: priority, Log: opts.Log}
	if addon != nil {
		searcher.Dense = addon
	}
	content := &httpapi.Content{Route: sessions.Route, Read: sessions.ReadRoute, Reads: reader, Search: searcher, Scope: scope}
	content.Routes(mux)
	inboxService := &inbox.Service{Store: db}
	sessions.RegisterLocal("inbox webhooks", func(ctx context.Context, rt *session.Runtime) error {
		return inboxService.Run(ctx, rt.Scope(), rt.UserID(), func(ctx context.Context, batch *inbox.Batch) (wire.InboxBatch, error) {
			items, freshness, err := reader.JournalEvents(ctx, scope(rt), batch.Start.JournalIdentity, batch.Entries)
			return wire.InboxBatch{Items: items, Freshness: freshness}, err
		})
	})
	if _, err := sessions.Reload(ctx); err != nil {
		opts.Log.Error("cannot load the login registry", "error", err)
	}
	inboxes := &httpapi.Inboxes{Route: sessions.Route, Read: sessions.ReadRoute, Consented: sessions.Consented, Service: inboxService, Reads: reader, Scope: scope}
	inboxes.Routes(mux)
	watch := &httpapi.Watch{Route: sessions.Route, Bus: events, Reads: reader, Scope: scope, Login: sessions.Login}
	watch.Routes(mux)
	mutations := &httpapi.Mutations{
		Consented: sessions.Consented, Scope: scope,
		Mutator: &mutate.Mutator{Store: db, Reads: reader, Applier: applier, Log: opts.Log, UploadLimit: uploadLimit},
	}
	mutations.Routes(mux)
	drafts := &httpapi.Drafts{Route: sessions.Route, Scope: scope, Mutator: mutations.Mutator}
	drafts.Routes(mux)
	files := &httpapi.Files{Route: sessions.Route, Store: db}
	files.Routes(mux)
	if smoke {
		httpapi.SmokeRoutes(mux, sessions, syncer)
		opts.Log.Info("smoke endpoints enabled")
	}

	opts.Log.Info("daemon listening", "socket", paths.Socket, "version", opts.Version, "protocol", ipc.Protocol)
	err = Serve(ctx, ln, httpapi.Handler(mux, opts.Version, window))
	opts.Log.Info("daemon stopped")
	return err
}
