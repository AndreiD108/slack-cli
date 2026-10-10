package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	stdsync "sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"
	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/failure"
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
	Workers int
	// Applier applies feed events; nil runs no feed, so nothing reconciles.
	Applier *apply.Applier
	// Socket overrides the feed's connection settings.
	Socket slackws.Options
	// KeepFrames is each feed's live.Options.Keep.
	KeepFrames int
	// Bus receives the feed's lifecycle events (bus.KindFeedDown,
	// bus.KindFeedStopped) for watchers; nil publishes none.
	Bus *bus.Bus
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
	c := newCrawl(login, s.opts.Store, log, s.opts.Now, s.opts.Workers)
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
	if f == nil {
		return c.run(ctx)
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := f.Run(ctx); err != nil && ctx.Err() == nil {
			log.Warn("feed stopped", "err", err)
		}
		onLive(false)
		lifecycle(bus.KindFeedStopped)
	}()
	err := c.run(ctx)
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

// Status reports every login in logins; one login when only one is given.
func (s *Syncer) Status(ctx context.Context, logins []*session.Runtime) (wire.SyncStatus, error) {
	out := wire.SyncStatus{Logins: make([]wire.SyncLogin, 0, len(logins))}
	for _, rt := range logins {
		l, err := s.status(ctx, rt)
		if err != nil {
			return wire.SyncStatus{}, err
		}
		out.Logins = append(out.Logins, l)
	}
	return out, nil
}

func (s *Syncer) status(ctx context.Context, rt *session.Runtime) (wire.SyncLogin, error) {
	l := wire.SyncLogin{
		Login: rt.Name(), Workspace: rt.Workspace(), TeamID: rt.TeamID(),
		PaceIntervalMS: rt.Client().Interval().Milliseconds(),
	}
	s.mu.Lock()
	c, f := s.crawls[rt.Name()], s.feeds[rt.Name()]
	s.mu.Unlock()
	var snap Snapshot
	l.Feed.State = wire.FeedOff
	if c != nil && c.login == Login(rt) {
		snap = c.sched.Snapshot()
		if f != nil && snap.Running {
			fs := f.Status()
			l.Feed.State, l.Feed.Since = string(fs.State), fs.Since.UTC().Format(time.RFC3339)
			if len(fs.Unhandled) > 0 {
				l.Feed.IgnoredEvents = fs.Unhandled
			}
		}
	}
	switch {
	case rt.Blocked() != nil:
		l.State, l.NextStep = wire.SyncBlocked, failure.From(rt.Blocked()).NextStep
	case rt.Expired() != nil:
		l.State, l.NextStep = wire.SyncExpired, failure.From(rt.Expired()).NextStep
	case !rt.SyncEnabled():
		l.State = wire.SyncDisabled
		l.NextStep = fmt.Sprintf("run `slack-cli sync enable --login %s` to start it", rt.Name())
	case !snap.Running:
		l.State = wire.SyncStarting
	case snap.Pending > 0:
		l.State, l.Phase = wire.SyncSyncing, snap.Phase
	default:
		l.State = wire.SyncIdle
	}
	if e := snap.LastError; e != nil {
		l.LastError = &wire.SyncLastError{Unit: e.Unit, Message: e.Message, At: e.At.UTC().Format(time.RFC3339)}
	}
	if rt.Blocked() != nil {
		return l, nil
	}
	rows, err := coverage.List(ctx, s.opts.Store.Reader(), rt.TeamID())
	if err != nil {
		return l, err
	}
	l.Tiers, l.OldestTS = tiers(rows)
	if l.Tiers.Repair, err = repairProgress(ctx, s.opts.Store, rt.TeamID(), rows); err != nil {
		return l, err
	}
	l.Feed.Current, l.Feed.Reconciling = freshness(rows)
	l.Tiers.Unjoined.RescanEvery = authreg.FormatPeriod(rt.UnjoinedRescan())
	l.HistoryDays = rt.HistoryDays()
	if floor := rt.HistoryFloor(); !floor.IsZero() {
		l.HistoryFloorTS = slackTS(floor)
	}
	if l.Messages, err = s.opts.Store.MessageCount(ctx, rt.TeamID()); err != nil {
		return l, err
	}
	return l, nil
}

// tiers counts conversations per sync stage and finds the oldest timestamp
// member coverage reaches.
func tiers(rows []coverage.Listed) (wire.SyncTiers, string) {
	var t wire.SyncTiers
	oldest := ""
	var rescanned time.Time
	partial := func(reason string) {
		if t.Partial == nil {
			t.Partial = map[string]int{}
		}
		t.Partial[reason]++
	}
	for i := range rows {
		r := &rows[i]
		switch {
		case r.Joined:
		case r.Kind == string(store.KindChannel):
			unjoined(&t.Unjoined, r, &rescanned)
			continue
		default:
			if r.State == coverage.Partial {
				partial(r.Reason)
			}
			continue
		}
		if r.State == coverage.Hydrating {
			t.Window.Remaining++
		} else {
			t.Window.Done++
		}
		if r.HistoryExhausted && r.State != coverage.Hydrating {
			t.Full.Done++
		} else {
			t.Full.Remaining++
		}
		if r.State == coverage.Partial {
			partial(r.Reason)
		}
		if r.OldestTS != "" && (oldest == "" || r.OldestTS < oldest) {
			oldest = r.OldestTS
		}
	}
	if !rescanned.IsZero() {
		t.Unjoined.OldestRescanAt = rescanned.UTC().Format(time.RFC3339)
	}
	return t, oldest
}

// freshness counts member conversations that are current and those waiting
// for reconciliation.
func freshness(rows []coverage.Listed) (current, reconciling int) {
	for i := range rows {
		switch r := &rows[i]; {
		case !r.Joined:
		case r.State == coverage.Current:
			current++
		case r.State == coverage.Stale || r.State == coverage.Gap:
			reconciling++
		}
	}
	return current, reconciling
}

// unjoined counts one unjoined public channel and lowers *rescanned to its
// last rescan.
func unjoined(u *wire.SyncUnjoined, r *coverage.Listed, rescanned *time.Time) {
	if r.State == coverage.Partial && r.Reason == coverage.ReasonNotMember {
		u.NotMember++
		return
	}
	if r.NewestTS != "" && r.HistoryExhausted {
		u.History.Done++
	} else {
		u.History.Remaining++
	}
	if at := r.LastRescanAt; !at.IsZero() && (rescanned.IsZero() || at.Before(*rescanned)) {
		*rescanned = at
	}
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
