package bus

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var t0 = time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)

func ev(i int) Event {
	return Event{Kind: "message", Login: "a", Conversation: "C1", TS: fmt.Sprintf("17000000%02d.000000", i)}
}

// drain reads every item that is queued now.
func drain(t *testing.T, q *Queue) []Item {
	t.Helper()
	var out []Item
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		it, err := q.Next(ctx)
		cancel()
		if err != nil {
			return out
		}
		out = append(out, it)
	}
}

func TestQueueOverflowOneGap(t *testing.T) {
	q := NewQueue(3, func() time.Time { return t0 })
	for i := range 10 {
		q.Push(ev(i))
	}
	q.Push(ev(10)) // still full: one run of drops
	items := drain(t, q)
	require.Len(t, items, 4)
	for i := range 3 {
		assert.Equal(t, ev(i).TS, items[i].Event.TS)
	}
	assert.Equal(t, &Gap{Dropped: 8, FromTS: ev(3).TS, ToTS: ev(10).TS, At: t0}, items[3].Gap)

	// Room again: the next run of drops is its own gap, after the events
	// queued before it.
	for i := 11; i < 16; i++ {
		q.Push(ev(i))
	}
	items = drain(t, q)
	require.Len(t, items, 4)
	assert.Equal(t, ev(13).TS, items[2].Event.TS)
	assert.Equal(t, 2, items[3].Gap.Dropped)
}

func TestQueueGapBeforeNextEvent(t *testing.T) {
	q := NewQueue(1, nil)
	q.Push(ev(1))
	q.Push(ev(2)) // dropped
	it, err := q.Next(context.Background())
	require.NoError(t, err)
	assert.Equal(t, ev(1).TS, it.Event.TS)
	q.Push(ev(3)) // room: the gap goes ahead of it
	items := drain(t, q)
	require.Len(t, items, 2)
	assert.Equal(t, 1, items[0].Gap.Dropped)
	assert.Equal(t, ev(3).TS, items[1].Event.TS)
}

func TestQueueFeedMarks(t *testing.T) {
	q := NewQueue(2, func() time.Time { return t0 })
	q.Push(ev(1))
	q.Push(Event{Kind: KindFeedDown, Login: "a"})
	q.Push(Event{Kind: KindFeedDown, Login: "a"}) // flapping shares the gap
	q.Push(ev(2))
	q.Push(ev(3)) // full: dropped
	q.Push(Event{Kind: KindFeedStopped, Login: "a"})
	items := drain(t, q)
	require.Len(t, items, 4)
	assert.Equal(t, &Gap{Disconnected: true, At: t0}, items[1].Gap)
	assert.Equal(t, ev(2).TS, items[2].Event.TS)
	assert.Equal(t, &Gap{Dropped: 1, FromTS: ev(3).TS, ToTS: ev(3).TS, Stopped: true, At: t0}, items[3].Gap)
}

func TestQueueMarkNeverDroppedWhenFull(t *testing.T) {
	q := NewQueue(1, nil)
	q.Push(ev(1))
	q.Push(Event{Kind: KindFeedStopped, Login: "a"})
	items := drain(t, q)
	require.Len(t, items, 2)
	assert.True(t, items[1].Gap.Stopped)
	assert.Zero(t, items[1].Gap.Dropped)
}

func TestQueueNextWaitsAndCancels(t *testing.T) {
	q := NewQueue(1, nil)
	got := make(chan Item, 1)
	go func() {
		it, err := q.Next(context.Background())
		assert.NoError(t, err)
		got <- it
	}()
	time.Sleep(10 * time.Millisecond)
	q.Push(ev(1))
	select {
	case it := <-got:
		assert.Equal(t, ev(1).TS, it.Event.TS)
	case <-time.After(time.Second):
		t.Fatal("Next did not wake on Push")
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	q.Push(ev(2))
	_, err := q.Next(ctx)
	assert.ErrorIs(t, err, context.Canceled, "cancel wins over queued items")
}
