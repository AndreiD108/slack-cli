package index

import (
	"context"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/search/chunker"
)

// A timeline change at position p can only alter the chunk of a seed with
// fewer than zoneReach tokens of messages between it and p: growth stops at
// Min and overlap at OverlapCap. Such a seed's chunk reaches at most
// contextReach tokens past itself, so that much is loaded beyond the zone.
const (
	zoneReach    = chunker.Min
	contextReach = chunker.GrowthCap
)

var pageSize = 64 // tests lower it to cross page boundaries

// window is a loaded stretch of the timeline. Seeds from..to (exclusive)
// are re-chunked, and they replace the stored timeline chunks keyed in
// [lo, hi].
type window struct {
	msgs     []message
	from, to int
	lo, hi   string
}

func weight(m message) int {
	if m.Tokens < 0 {
		return zoneReach
	}
	return m.Tokens
}

// walk classifies messages outward from a position: zone seeds first, then
// context, until contextReach tokens of context are collected.
type walk struct {
	between, context int
	zone             int // messages walked that are zone seeds
	walked           int
}

// take walks one message; a message at a position is a seed and adds no
// distance, since distance counts the messages strictly between.
func (w *walk) take(m message, position bool) (done bool) {
	w.walked++
	if position {
		w.restart()
		return false
	}
	if w.between < zoneReach {
		w.zone = w.walked
		w.between += weight(m)
		return false
	}
	w.context += weight(m)
	return w.context >= contextReach
}

// restart puts a position right after the messages walked so far: each of
// them may reach it, so all join the zone.
func (w *walk) restart() {
	w.between, w.context = 0, 0
	w.zone = w.walked
}

// windows groups the sorted, distinct timeline positions into windows.
func (l *loader) windows(ctx context.Context, positions []string) ([]window, error) {
	var out []window
	for len(positions) > 0 {
		w, rest, err := l.window(ctx, positions)
		if err != nil {
			return nil, err
		}
		out = append(out, w)
		positions = rest
	}
	return out, nil
}

// window loads the window that starts at positions[0], absorbing later
// positions its right side reaches, and returns the positions left over.
func (l *loader) window(ctx context.Context, positions []string) (window, []string, error) {
	p := positions[0]
	var left []message // outward: nearest first
	lw := walk{}
	for cursor, done := p, false; !done; {
		page, err := l.timelineBefore(ctx, cursor, pageSize)
		if err != nil {
			return window{}, nil, err
		}
		for _, m := range page {
			left = append(left, m)
			if lw.take(m, false) {
				done = true
				break
			}
		}
		if len(page) < pageSize {
			break
		}
		cursor = page[len(page)-1].TS
	}
	var right []message
	rw := walk{}
	next := 1
	for cursor, first, done := p, true, false; !done; first = false {
		page, err := l.timelineAfter(ctx, cursor, first, pageSize)
		if err != nil {
			return window{}, nil, err
		}
		for _, m := range page {
			at := m.TS == p
			for next < len(positions) && positions[next] <= m.TS {
				at = at || positions[next] == m.TS
				if positions[next] < m.TS {
					rw.restart()
				}
				next++
			}
			right = append(right, m)
			if rw.take(m, at) {
				done = true
				break
			}
		}
		if !done && len(page) < pageSize {
			if next < len(positions) { // positions past the timeline's end
				rw.restart()
			}
			next = len(positions)
			break
		}
		if len(page) > 0 {
			cursor = page[len(page)-1].TS
		}
	}
	slices.Reverse(left)
	w := window{
		msgs: append(left, right...),
		from: len(left) - lw.zone,
		to:   len(left) + rw.zone,
		lo:   p,
		hi:   positions[next-1],
	}
	if w.from < w.to {
		w.lo = min(w.lo, w.msgs[w.from].TS)
		w.hi = max(w.hi, w.msgs[w.to-1].TS)
	}
	return w, positions[next:], nil
}

// chunks builds the window's seeds.
func (w window) chunks() []built {
	msgs := messagesOf(w.msgs)
	var out []built
	for i := w.from; i < w.to; i++ {
		for _, c := range chunker.Seed(msgs, i) {
			out = append(out, newBuilt(containerTimeline, w.msgs[i].TS, "", c, w.msgs))
		}
	}
	return out
}
