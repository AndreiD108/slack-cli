package sync

import (
	"context"
	"fmt"
	"log/slog"
	stdsync "sync"
	"time"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// SyncerOptions configure a Syncer.
type SyncerOptions struct {
	Store *store.Store
	Log   *slog.Logger
	Now   func() time.Time // default time.Now
	// Workers bounds each login's units in flight; default 2.
	Workers int
}

// Syncer runs the crawl of every login the session starts it for and
// reports their progress.
type Syncer struct {
	opts SyncerOptions

	mu     stdsync.Mutex
	crawls map[string]*crawl // by login name; the latest run, also once stopped
}

// NewSyncer builds a Syncer; register Service with the session manager.
func NewSyncer(opts SyncerOptions) *Syncer {
	if opts.Now == nil {
		opts.Now = time.Now
	}
	return &Syncer{opts: opts, crawls: map[string]*crawl{}}
}

// Service is the session.Service that hydrates one login until ctx ends.
func (s *Syncer) Service(ctx context.Context, rt *session.Runtime) error {
	return s.run(ctx, rt)
}

func (s *Syncer) run(ctx context.Context, login Login) error {
	c := newCrawl(login, s.opts.Store, s.opts.Log.With("login", login.Name()), s.opts.Now, s.opts.Workers)
	s.mu.Lock()
	s.crawls[login.Name()] = c
	s.mu.Unlock()
	return c.run(ctx)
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
	c := s.crawls[rt.Name()]
	s.mu.Unlock()
	var snap Snapshot
	if c != nil && c.login == Login(rt) {
		snap = c.sched.Snapshot()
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
	l.Tiers.Unjoined.RescanEvery = authreg.FormatPeriod(rt.UnjoinedRescan())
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
