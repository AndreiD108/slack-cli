package sync

import (
	"context"
	"fmt"
	"time"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/session"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/internal/sync/live"
)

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
	if c != nil && c.login != Login(rt) {
		c, f = nil, nil
	}
	snap := running(c, f, &l)
	syncing := false
	switch {
	case rt.Blocked() != nil:
		l.State, l.NextStep = wire.SyncBlocked, failure.From(rt.Blocked()).NextStep
	case rt.Expired() != nil:
		l.State, l.NextStep = wire.SyncExpired, failure.From(rt.Expired()).NextStep
	case !rt.SyncEnabled():
		l.State = wire.SyncDisabled
		l.NextStep = fmt.Sprintf("run `slack-cli sync enable --login %s` to start it", rt.Name())
	default:
		l.State, l.Phase = stateOf(snap)
		syncing = c != nil
	}
	if rt.Blocked() != nil {
		return l, nil
	}
	h := rt.History()
	l.HistoryDays, l.HistoryFloorTS, l.UnjoinedHistoryDays = h.Days, floorTS(h.Floor(false)), h.UnjoinedDays
	if err := s.counts(ctx, rt.TeamID(), h, s.opts.Now(), &l); err != nil {
		return l, err
	}
	if syncing {
		c.rates.fill(c.now(), &l)
	}
	l.Tiers.Unjoined.RescanEvery = authreg.FormatPeriod(rt.UnjoinedRescan())
	return l, nil
}

// running fills l's feed state and last error from a login's crawl and feed
// and returns the scheduler's snapshot; a nil crawl is a login that does not
// sync. Shared by `sync status` and the progress log.
func running(c *crawl, f *live.Feed, l *wire.SyncLogin) Snapshot {
	l.Feed.State = wire.FeedOff
	if c == nil {
		return Snapshot{}
	}
	snap := c.sched.Snapshot()
	if f != nil && snap.Running {
		fs := f.Status()
		l.Feed.State, l.Feed.Since = string(fs.State), fs.Since.UTC().Format(time.RFC3339)
		if len(fs.Unhandled) > 0 {
			l.Feed.IgnoredEvents = fs.Unhandled
		}
	}
	if e := snap.LastError; e != nil {
		l.LastError = &wire.SyncLastError{Unit: e.Unit, Message: e.Message, At: e.At.UTC().Format(time.RFC3339)}
	}
	return snap
}

// stateOf is the sync state and phase of a login whose sync is enabled.
func stateOf(snap Snapshot) (state, phase string) {
	switch {
	case !snap.Running:
		return wire.SyncStarting, ""
	case snap.Pending > 0:
		return wire.SyncSyncing, snap.Phase
	default:
		return wire.SyncIdle, ""
	}
}

// counts fills l's tiers against the history floors, oldest timestamp, feed
// coverage, and message count from the store. Shared by `sync status` and
// the progress log.
func (s *Syncer) counts(ctx context.Context, team string, h authreg.History, now time.Time, l *wire.SyncLogin) error {
	rows, err := coverage.List(ctx, s.opts.Store.Reader(), team)
	if err != nil {
		return err
	}
	l.Tiers, l.OldestTS = tiers(rows, h, now)
	if l.Tiers.Repair, err = repairProgress(ctx, s.opts.Store, team, rows, h, now.Location()); err != nil {
		return err
	}
	l.Feed.Current, l.Feed.Reconciling = freshness(rows)
	l.Messages, err = s.opts.Store.MessageCount(ctx, team)
	return err
}

// tiers counts conversations per sync stage, each segment done as the
// planner judges it against the segments at now and each conversation's
// floor, and finds the oldest timestamp member coverage reaches. Unjoined
// history days of 0 count no unjoined history and no rescan.
func tiers(rows []coverage.Listed, h authreg.History, now time.Time) (wire.SyncTiers, string) {
	segs := segments(h, now)
	t := wire.SyncTiers{Segments: make([]wire.SyncSegment, len(segs))}
	for i, s := range segs {
		t.Segments[i].UntilDays = s.days
	}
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
		case store.UnjoinedPublic(store.Kind(r.Kind), false):
			unjoined(&t.Unjoined, r, h, &rescanned)
			continue
		default:
			if r.State == coverage.Partial {
				partial(r.Reason)
			}
			continue
		}
		countSegments(t.Segments, segs, &r.Row, !coverage.HistoryPending(&r.Row, true, effectiveFloor(h, store.Kind(r.Kind), true)))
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
func unjoined(u *wire.SyncUnjoined, r *coverage.Listed, h authreg.History, rescanned *time.Time) {
	if r.State == coverage.Partial && r.Reason == coverage.ReasonNotMember {
		u.NotMember++
		return
	}
	if r.State == coverage.Partial && r.Reason == coverage.ReasonNotFound {
		u.NotFound++
		return
	}
	if h.UnjoinedOff() {
		return
	}
	countHistory(&u.History, &r.Row, !coverage.HistoryPending(&r.Row, false, effectiveFloor(h, store.KindChannel, false)))
	if at := r.LastRescanAt; !r.Archived && !at.IsZero() && (rescanned.IsZero() || at.Before(*rescanned)) {
		*rescanned = at
	}
}

// countSegments counts one member conversation in every segment: done
// before the one it still has history in, or everywhere once its history
// is done.
func countSegments(t []wire.SyncSegment, segs []segment, r *coverage.Row, done bool) {
	at := segmentOf(segs, r)
	last := len(t) - 1
	for i := range t {
		switch p := &t[i].SyncProgress; {
		case i == last:
			countHistory(p, r, done)
		case done || i < at:
			p.Done++
		default:
			p.Remaining++
		}
	}
}

// countHistory counts one conversation of a history tier: done as capped at the
// floor or exhausted, else remaining.
func countHistory(p *wire.SyncProgress, r *coverage.Row, done bool) {
	switch {
	case !done:
		p.Remaining++
		return
	case r.HistoryCapped:
		p.Capped++
	default:
		p.Exhausted++
	}
	p.Done++
}
