package bus

import (
	"context"
	"sync"
	"time"
)

// Gap is what a watcher missed between two delivered events: events a full
// Queue dropped, and feed transitions.
type Gap struct {
	Dropped      int
	FromTS, ToTS string    // ts range of the dropped events that name a message
	Disconnected bool      // the feed went down: events Slack sent meanwhile never arrive
	Stopped      bool      // the feed's service ended; the session may be gone
	At           time.Time // when the gap began
}

// Item is one delivered entry: an event or a gap.
type Item struct {
	Event *Event
	Gap   *Gap
}

// Queue is one watcher's bounded buffer between the publisher and a slow
// reader. Push never blocks: past size waiting events it drops and counts,
// and the reader gets one Gap for each run of drops, in order.
type Queue struct {
	size int
	now  func() time.Time

	mu      sync.Mutex
	items   []Item
	events  int  // events in items
	pending *Gap // drops since the queue filled, not yet in items
	ready   chan struct{}
}

// NewQueue returns a queue holding at most size events; now stamps gaps
// (nil: time.Now).
func NewQueue(size int, now func() time.Time) *Queue {
	if now == nil {
		now = time.Now
	}
	return &Queue{size: size, now: now, ready: make(chan struct{}, 1)}
}

// Push queues e. A full queue drops it into the pending gap; lifecycle
// kinds become gap marks, so they are never lost to a full queue.
func (q *Queue) Push(e Event) {
	q.mu.Lock()
	defer q.mu.Unlock()
	switch e.Kind {
	case KindFeedDown:
		q.markLocked(func(g *Gap) { g.Disconnected = true })
	case KindFeedStopped:
		q.markLocked(func(g *Gap) { g.Stopped = true })
	default:
		if q.events >= q.size {
			if q.pending == nil {
				q.pending = &Gap{At: q.now()}
			}
			q.pending.Dropped++
			widen(q.pending, e.TS)
			return
		}
		q.flushLocked()
		q.items = append(q.items, Item{Event: &e})
		q.events++
	}
	q.signal()
}

// markLocked sets a feed mark on the pending gap, the gap at the tail, or a
// new gap: consecutive marks share one gap, so marks never grow the queue
// past one gap per queued event.
func (q *Queue) markLocked(set func(*Gap)) {
	switch {
	case q.pending != nil:
		set(q.pending)
	case len(q.items) > 0 && q.items[len(q.items)-1].Gap != nil:
		set(q.items[len(q.items)-1].Gap)
	default:
		g := &Gap{At: q.now()}
		set(g)
		q.items = append(q.items, Item{Gap: g})
	}
}

// flushLocked queues the pending gap ahead of the next event, merged into a
// gap already at the tail.
func (q *Queue) flushLocked() {
	p := q.pending
	if p == nil {
		return
	}
	q.pending = nil
	if n := len(q.items); n > 0 && q.items[n-1].Gap != nil {
		g := q.items[n-1].Gap
		g.Dropped += p.Dropped
		widen(g, p.FromTS)
		widen(g, p.ToTS)
		g.Disconnected = g.Disconnected || p.Disconnected
		g.Stopped = g.Stopped || p.Stopped
		return
	}
	q.items = append(q.items, Item{Gap: p})
}

func (q *Queue) signal() {
	select {
	case q.ready <- struct{}{}:
	default:
	}
}

// Next waits for the next item until ctx ends.
func (q *Queue) Next(ctx context.Context) (Item, error) {
	for {
		if err := ctx.Err(); err != nil {
			return Item{}, err
		}
		q.mu.Lock()
		if len(q.items) == 0 {
			q.flushLocked()
		}
		if len(q.items) > 0 {
			it := q.items[0]
			q.items[0] = Item{}
			q.items = q.items[1:]
			if it.Event != nil {
				q.events--
			}
			q.mu.Unlock()
			return it, nil
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return Item{}, ctx.Err()
		case <-q.ready:
		}
	}
}

// widen extends g's ts range to ts; ts compare as text at fixed width.
func widen(g *Gap, ts string) {
	if ts == "" {
		return
	}
	if g.FromTS == "" || ts < g.FromTS {
		g.FromTS = ts
	}
	if ts > g.ToTS {
		g.ToTS = ts
	}
}
