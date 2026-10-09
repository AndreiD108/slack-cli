package bus

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPublishReachesSubscribersUntilCancel(t *testing.T) {
	b := New()
	var a, c []string
	cancelA := b.Subscribe(func(e Event) { a = append(a, e.TS) })
	b.Subscribe(func(e Event) { c = append(c, e.TS) })

	b.Publish(Event{Kind: "message", TS: "1"})
	cancelA()
	b.Publish(Event{Kind: "message", TS: "2"})

	assert.Equal(t, []string{"1"}, a)
	assert.Equal(t, []string{"1", "2"}, c)
}

func TestNilBusDrops(t *testing.T) {
	var b *Bus
	assert.NotPanics(t, func() { b.Publish(Event{Kind: "message"}) })
}
