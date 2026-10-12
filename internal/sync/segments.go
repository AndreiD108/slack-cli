package sync

import (
	"cmp"
	"fmt"
	"slices"
	"time"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Segment ends besides the history minimum and the floor. The first
// segment is a member conversation's hydration, and a rejoin skips kept
// coverage only past it, so recent thread parents show their newest replies.
const (
	RecentSegment = 7 * 24 * time.Hour
	MonthSegment  = 30 * 24 * time.Hour
)

const day = 24 * time.Hour

// Groups of a segment, worked in this order.
const (
	groupDMs = iota // DMs and group DMs
	groupChannels
	groups
)

var groupNames = [groups]string{"dms", "channels"}

// segment is one layer of member history: from the previous segment's end
// back to bottom.
type segment struct {
	days   int64  // age of the oldest end; the last segment's is the floor's days
	bottom string // oldest end as a Slack timestamp; "" for the last, which the floor caps
}

// segmentDays are the ages the segments before the last end at: 7 and 30
// days, the history minimum, and twice it when days is at least four times
// it. Ages at or past days fall into the last segment; without a floor all
// stay.
func segmentDays(days, minDays int64, floored bool) []int64 {
	ends := []int64{int64(RecentSegment / day), int64(MonthSegment / day), minDays}
	if days >= 4*minDays {
		ends = append(ends, 2*minDays)
	}
	slices.Sort(ends)
	ends = slices.Compact(ends)
	if floored {
		ends = slices.DeleteFunc(ends, func(d int64) bool { return d >= days })
	}
	return ends
}

// segments are the member history segments at now, newest first; the last
// ends at the member floor.
func segments(h authreg.History, now time.Time) []segment {
	ends := segmentDays(h.Days, authreg.MinHistoryDays, !h.Floor(false).IsZero())
	out := make([]segment, 0, len(ends)+1)
	for _, d := range ends {
		out = append(out, segment{days: d, bottom: slackTS(now.Add(-time.Duration(d) * day))})
	}
	return append(out, segment{days: h.Days})
}

// segmentOf is the first segment a member conversation still has history
// in: the first while it hydrates, else the first after it whose bottom its
// stored history has not reached. Hydration ends the first segment even when
// Slack had nothing older inside it.
func segmentOf(segs []segment, r *coverage.Row) int {
	if r.State == coverage.Hydrating || r.OldestTS == "" {
		return 0
	}
	for i := min(1, len(segs)-1); i < len(segs); i++ {
		if s := segs[i]; s.bottom == "" || r.OldestTS > s.bottom {
			return i
		}
	}
	return len(segs) - 1
}

// segmentAt is the segment holding ts.
func segmentAt(segs []segment, ts string) int {
	for i, s := range segs {
		if s.bottom == "" || ts > s.bottom {
			return i
		}
	}
	return len(segs) - 1
}

// crossed reports whether paging from position from down to to passed a
// segment's bottom, which moves the conversation to a later ring.
func crossed(segs []segment, from, to string) bool {
	for _, s := range segs {
		if s.bottom != "" && to <= s.bottom && (from == "" || from > s.bottom) {
			return true
		}
	}
	return false
}

func groupOf(kind string) int {
	if store.Kind(kind) == store.KindDM || store.Kind(kind) == store.KindGroupDM {
		return groupDMs
	}
	return groupChannels
}

// segmentRing is the ring of group in segment i of segs.
func segmentRing(segs []segment, i, group int) Ring {
	return Ring{Rank: i*groups + group, Name: segmentName(segs[i].days) + " " + groupNames[group]}
}

// segmentName labels a segment by its age in days; "all" when no floor ends it.
func segmentName(days int64) string {
	if days == 0 {
		return "all"
	}
	return fmt.Sprintf("%dd", days)
}

// unjoinedRing follows every segment ring.
func unjoinedRing(segs []segment) Ring {
	return Ring{Rank: len(segs) * groups, Name: "unjoined"}
}

// ringed is a planned history unit with what orders its ring.
type ringed struct {
	unit     *history
	stepped  time.Time // last step; zero before one
	activity string
}

// ringOrder sorts planned history units into ring order: the longest since
// its last step first, never stepped before all, then the most recently
// active.
func ringOrder(out []ringed) []Unit {
	slices.SortStableFunc(out, func(a, b ringed) int {
		return cmp.Or(cmp.Compare(a.unit.ring.Rank, b.unit.ring.Rank),
			a.stepped.Compare(b.stepped), cmp.Compare(b.activity, a.activity))
	})
	units := make([]Unit, len(out))
	for i, p := range out {
		units[i] = p.unit
	}
	return units
}

// planHistory gives every member conversation that is not frozen and has
// history or thread targets left above its floor a history unit in the ring
// of its segment and group. A conversation capped at a floor since raised
// has history left. Pending threads, by their newest parent in threads, hold
// a conversation in the segment they belong to until they drain.
func (c *crawl) planHistory(rows []coverage.Listed, threads map[string]string) []Unit {
	segs := c.segments()
	floor := c.memberFloor()
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []ringed
	for i := range rows {
		r := &rows[i]
		parent := threads[r.ConversationID]
		if !r.Joined || r.State == coverage.Partial || parent == "" && !coverage.HistoryPending(&r.Row, true, floor) {
			continue
		}
		seg := segmentOf(segs, &r.Row)
		if parent != "" {
			seg = min(seg, segmentAt(segs, parent))
		}
		out = append(out, ringed{
			unit: &history{
				c: c, conversation: r.ConversationID, created: r.Created,
				ring: segmentRing(segs, seg, groupOf(r.Kind)),
			},
			stepped:  r.SteppedAt,
			activity: max(c.activity[r.ConversationID], r.LatestTS),
		})
	}
	return ringOrder(out)
}

// segments are the login's member history segments now.
func (c *crawl) segments() []segment {
	return segments(c.login.History(), c.now())
}
