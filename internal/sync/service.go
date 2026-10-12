package sync

import (
	"context"
	"encoding/json"
	"log/slog"
	stdsync "sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/foreground"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/internal/sync/live"
	"github.com/AndreiD108/slack-cli/internal/sync/live/slackws"
)

// SyncerOptions configure a Syncer.
type SyncerOptions struct {
	Store *store.Store
	Log   *slog.Logger
	Now   func() time.Time // default time.Now
	// Workers bounds each login's units in flight; default 2.
	Workers  int
	Priority *foreground.Gate
	// Applier applies feed events; nil runs no feed, so nothing reconciles.
	Applier *apply.Applier
	// Socket overrides the feed's connection settings.
	Socket slackws.Options
	// KeepFrames is each feed's live.Options.Keep.
	KeepFrames int
	// Bus receives the feed's lifecycle events (bus.KindFeedDown,
	// bus.KindFeedStopped) for watchers; nil publishes none.
	Bus *bus.Bus
	// ProgressEvery and PhaseSettle time the `sync progress` log lines;
	// defaults ProgressEvery and PhaseSettle.
	ProgressEvery time.Duration
	PhaseSettle   *time.Duration
}

// Syncer runs the crawl and the feed of every login the session starts it
// for and reports their progress.
type Syncer struct {
	opts SyncerOptions

	mu     stdsync.Mutex
	crawls map[string]*crawl     // by login name; the latest run, also once stopped
	feeds  map[string]*live.Feed // by login name; nil without an Applier
}

// NewSyncer builds a Syncer; register Service with the session manager.
func NewSyncer(opts SyncerOptions) *Syncer {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.ProgressEvery <= 0 {
		opts.ProgressEvery = ProgressEvery
	}
	if opts.PhaseSettle == nil {
		settle := PhaseSettle
		opts.PhaseSettle = &settle
	}
	return &Syncer{opts: opts, crawls: map[string]*crawl{}, feeds: map[string]*live.Feed{}}
}

// Service is the session.Service that hydrates one login until ctx ends.
func (s *Syncer) Service(ctx context.Context, rt *session.Runtime) error {
	return s.run(ctx, rt)
}

// run crawls until ctx ends, with the feed beside it. A feed that stops
// early (a replaced or rejected session) leaves the crawl running without
// reconciliation; the session restarts both on a new generation.
func (s *Syncer) run(ctx context.Context, login Login) error {
	log := s.opts.Log.With("login", login.Name())
	p := &progress{log: log, every: s.opts.ProgressEvery, settle: *s.opts.PhaseSettle}
	c := newCrawl(login, s.opts.Store, log, s.opts.Now, s.opts.Workers, p.phase)
	lifecycle := func(kind string) {
		s.opts.Bus.Publish(bus.Event{
			Kind: kind, Login: login.Name(), Workspace: login.Workspace(), TeamID: login.TeamID(), UserID: login.UserID(),
		})
	}
	// onLive runs on the feed's goroutine only.
	wasLive := false
	onLive := func(up bool) {
		c.setLive(up)
		if wasLive && !up {
			lifecycle(bus.KindFeedDown)
		}
		wasLive = up
	}
	var f *live.Feed
	if s.opts.Applier != nil {
		f = live.New(login, live.Options{
			Store: s.opts.Store, Applier: s.opts.Applier, Log: log, Now: s.opts.Now,
			OnLive: onLive, OnUnknown: c.relist, Refresh: c.refreshKind, Socket: s.opts.Socket, Keep: s.opts.KeepFrames,
		})
	}
	s.mu.Lock()
	s.crawls[login.Name()] = c
	s.feeds[login.Name()] = f
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(ctx)
	background := s.opts.Priority.Background(ctx)
	p.read = func(ctx context.Context) (wire.SyncLogin, error) {
		if err := foreground.Wait(ctx); err != nil {
			return wire.SyncLogin{}, err
		}
		l := wire.SyncLogin{Login: login.Name(), Workspace: login.Workspace(), TeamID: login.TeamID()}
		l.State, l.Phase = stateOf(running(c, f, &l))
		if err := s.counts(ctx, login.TeamID(), login.History(), s.opts.Now(), &l); err != nil {
			return l, err
		}
		c.rates.fill(c.now(), &l)
		return l, nil
	}
	p.snapshot = c.sched.Snapshot
	wait := p.start(background)
	defer func() {
		cancel()
		wait()
	}()
	if f == nil {
		return c.run(background)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := f.Run(ctx); err != nil && ctx.Err() == nil {
			log.Warn("feed stopped", "err", err)
		}
		onLive(false)
		lifecycle(bus.KindFeedStopped)
	}()
	err := c.run(background)
	cancel()
	<-done
	return err
}

// Replan asks every running crawl to plan again, so a changed login setting
// read at plan time (the history floor, the rescan period) applies now.
func (s *Syncer) Replan() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.crawls {
		c.sched.Replan()
	}
}

// DropFeed ends rt's live feed connection as a network failure would.
// Reports false when the login has no live feed.
func (s *Syncer) DropFeed(rt *session.Runtime) bool {
	f := s.feed(rt)
	return f != nil && f.Drop()
}

// FeedFrames returns the raw frames rt's feed kept; nil without a feed.
func (s *Syncer) FeedFrames(rt *session.Runtime) []json.RawMessage {
	if f := s.feed(rt); f != nil {
		return f.Frames()
	}
	return nil
}

// feed is rt's feed; nil when rt runs none.
func (s *Syncer) feed(rt *session.Runtime) *live.Feed {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c := s.crawls[rt.Name()]; c == nil || c.login != Login(rt) {
		return nil
	}
	return s.feeds[rt.Name()]
}

// ReadState is what read freshness needs from a login's sync.
type ReadState struct {
	FeedLive bool // the feed is connected and applying changes
	// LiveSince is when the feed last went live. ListedAt and UsersListedAt
	// are when the last complete conversations and users listings started;
	// zero before one.
	LiveSince     time.Time
	ListedAt      time.Time
	UsersListedAt time.Time
	// Refreshed is when the last complete refresh of each organization
	// resource (personal.Resources) started; absent before one and while an
	// event the store could not apply waits for a later refresh.
	Refreshed map[string]time.Time
}

// ReadState reports rt's feed and directory listing; zero when rt does not sync.
func (s *Syncer) ReadState(rt *session.Runtime) ReadState {
	s.mu.Lock()
	c := s.crawls[rt.Name()]
	s.mu.Unlock()
	if c == nil || c.login != Login(rt) || !c.sched.Snapshot().Running {
		return ReadState{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return ReadState{
		FeedLive: c.live, LiveSince: c.liveSince, ListedAt: c.listedAt, UsersListedAt: c.usersListedAt,
		Refreshed: c.confirmedRefreshes(),
	}
}
