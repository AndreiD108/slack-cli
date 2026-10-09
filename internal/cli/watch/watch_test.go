package watch_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestUsageFailuresBeforeTheDaemon(t *testing.T) {
	e := newEnv(t)
	for name, args := range map[string][]string{
		"thread without ts":   {"watch", "--thread", "C1"},
		"thread bad ts":       {"watch", "--thread", "C1:12345"},
		"thread no conv":      {"watch", "--thread", ":1712345678.123456"},
		"unknown kind":        {"watch", "--kinds", "messages,pins"},
		"empty conversation":  {"watch", "--conversation", " "},
		"positional argument": {"watch", "general"},
		"consent code":        {"watch", "--consent-code", "x"},
		"prose":               {"watch", "--format", "prose"},
	} {
		r := e.run(args...)
		assert.Equal(t, 2, r.code, name)
		assert.Empty(t, r.stdout, name)
		assert.Equal(t, "usage", r.failure(t)["class"], name)
	}
}

func TestAbsentDaemonIsDaemonClass(t *testing.T) {
	r := newEnv(t).run("watch", "--conversation", "general", "--thread", "general:1712345678.1", "--kinds", "replies")
	assert.Equal(t, 8, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "daemon", r.failure(t)["class"])
}

func TestWatchQueryRoundTrip(t *testing.T) {
	q := wire.WatchQuery{
		Conversations: []string{"#general", "D1"},
		Threads:       []wire.WatchThread{{Conversation: "general", ThreadTS: "1712345678.100000"}},
		Kinds:         []string{"replies", "reactions"},
	}
	got, err := wire.ParseWatchQuery(q.Values())
	require.NoError(t, err)
	assert.Equal(t, q, got)

	th, err := wire.ParseWatchThread("#a:b:1712345678.1")
	require.NoError(t, err)
	assert.Equal(t, wire.WatchThread{Conversation: "#a:b", ThreadTS: "1712345678.100000"}, th, "split at the last colon, ts padded")

	got, err = wire.ParseWatchQuery(map[string][]string{"kinds": {"messages, messages"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"messages"}, got.Kinds)
}
