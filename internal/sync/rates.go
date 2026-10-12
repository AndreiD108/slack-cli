package sync

import (
	"fmt"
	"math"
	stdsync "sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// rateWindow is how far back the message rate counts.
const rateWindow = 60

// rates is one login's progress rates for this daemon run: an anchor per
// tier for its ETA and a ring of per-second message counts. Nothing persists.
type rates struct {
	mu      stdsync.Mutex
	anchors map[string]anchor
	stamps  [rateWindow]int64 // unix second each bucket counts
	counts  [rateWindow]int64
}

// anchor is a tier's first pending observation.
type anchor struct {
	at   time.Time
	done int
}

// wrote counts n messages a sync unit stored at now.
func (r *rates) wrote(now time.Time, n int) {
	if n <= 0 {
		return
	}
	sec := now.Unix()
	i := sec % rateWindow
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stamps[i] != sec {
		r.stamps[i], r.counts[i] = sec, 0
	}
	r.counts[i] += int64(n)
}

// perMinute is the messages stored over the last rateWindow seconds.
func (r *rates) perMinute(now time.Time) int64 {
	sec := now.Unix()
	r.mu.Lock()
	defer r.mu.Unlock()
	var sum int64
	for i, s := range r.stamps {
		if age := sec - s; age >= 0 && age < rateWindow {
			sum += r.counts[i]
		}
	}
	return sum
}

// fill sets every tier's rate and ETA of l, and its message rate while it
// syncs. Each call is an observation: a tier's anchor is its first pending
// observation, cleared when nothing remains, so a tier that reopens starts
// over.
func (r *rates) fill(now time.Time, l *wire.SyncLogin) {
	t := &l.Tiers
	r.mu.Lock()
	for i := range t.Segments {
		r.observe(now, segmentTier(t.Segments[i]), &t.Segments[i].SyncProgress)
	}
	if t.Repair != nil {
		r.observe(now, "repair", t.Repair)
	} else {
		delete(r.anchors, "repair")
	}
	r.observe(now, "unjoined", &t.Unjoined.History)
	r.mu.Unlock()
	if l.State == wire.SyncSyncing {
		n := r.perMinute(now)
		l.MessagesPerMinute = &n
	}
}

// planned drops the anchor of every tier the planner's coverage read finds
// with nothing remaining, or no longer finds; repairOwed false drops the
// repair tier's. Every coverage change re-plans, so a tier that finishes and
// reopens between two status reads anchors again.
func (r *rates) planned(t wire.SyncTiers, repairOwed bool) {
	remaining := map[string]int{"unjoined": t.Unjoined.History.Remaining}
	for _, s := range t.Segments {
		remaining[segmentTier(s)] = s.Remaining
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for tier := range r.anchors {
		if tier != "repair" && remaining[tier] == 0 {
			delete(r.anchors, tier)
		}
	}
	if !repairOwed {
		delete(r.anchors, "repair")
	}
}

// segmentTier is a segment's anchor key.
func segmentTier(s wire.SyncSegment) string {
	return fmt.Sprintf("segment/%d", s.UntilDays)
}

func (r *rates) observe(now time.Time, tier string, p *wire.SyncProgress) {
	if r.anchors == nil {
		r.anchors = map[string]anchor{}
	}
	a, ok := r.anchors[tier]
	switch {
	case p.Remaining == 0:
		delete(r.anchors, tier)
		return
	case !ok || p.Done < a.done:
		r.anchors[tier] = anchor{at: now, done: p.Done}
		return
	}
	elapsed := now.Sub(a.at).Hours()
	if p.Done == a.done || elapsed <= 0 {
		return
	}
	perHour := float64(p.Done-a.done) / elapsed
	p.RatePerHour = max(math.Round(perHour*10)/10, 0.1)
	p.ETASeconds = max(int64(math.Ceil(float64(p.Remaining)/perHour*3600)), 1)
}
