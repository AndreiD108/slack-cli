//go:build integration

package content_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func testEnumeration(t *testing.T, e *env, at func(int) string) {
	t.Helper()
	// Monitoring excludes C1 from default search, but cannot exclude enumeration.
	var conv wire.ConversationReply
	e.run("conversations", "monitoring", "C1", "on").decode(t, &conv)
	require.True(t, conv.Conversation.Monitoring)
	defer func() { e.run("conversations", "monitoring", "C1", "auto").decode(t, &conv) }()
	var keys []string
	cursor := ""
	for {
		args := []string{"messages", "list", "--limit", "2"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		var page wire.MessageList
		e.run(args...).decode(t, &page)
		for _, m := range page.Items {
			keys = append(keys, m.Conversation+"/"+m.TS)
		}
		assert.Empty(t, page.Freshness, "a current archive carries no freshness")
		if page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
		require.Less(t, len(keys), 20, "cursor must advance")
	}
	expected := []string{"D1/" + at(22), "D1/" + at(21), "D1/" + at(20), "C1/" + at(11), "C1/" + at(10)}
	for i := 4; i >= 0; i-- {
		expected = append(expected, "C1/"+at(i))
	}
	assert.Equal(t, expected, keys, "all messages exactly once, independent of relevance or tier")
	var filtered wire.MessageList
	e.run("messages", "list", "--user", "name-U0SELF", "--type", "dm", "--joined", "--since", at(21), "--until", at(22)).decode(t, &filtered)
	assert.Equal(t, []string{at(22), at(21)}, ids(filtered.Items, func(m wire.Message) string { return m.TS }))
	e.run("messages", "list", "--type", "dm", "--unjoined").decode(t, &filtered)
	assert.Empty(t, filtered.Items)
	var first wire.MessageList
	e.run("messages", "list", "--limit", "1").decode(t, &first)
	require.NotEmpty(t, first.NextCursor)
	e.run("messages", "list", "--cursor", first.NextCursor, "--full").decode(t, &filtered)
	require.Len(t, filtered.Items, 9)
	r := e.run("messages", "list", "--cursor", first.NextCursor, "--type", "dm")
	assert.Equal(t, 2, r.code)
	assert.Empty(t, r.stdout)
	testContains(t, e, at)
}

func testContains(t *testing.T, e *env, at func(int) string) {
	t.Helper()
	pages := func(args ...string) []string {
		t.Helper()
		var keys []string
		cursor := ""
		for range 10 {
			run := append([]string{}, args...)
			if cursor != "" {
				run = append(run, "--cursor", cursor)
			}
			var page wire.MessageList
			e.run(run...).decode(t, &page)
			for _, m := range page.Items {
				keys = append(keys, m.Conversation+"/"+m.TS)
			}
			if cursor = page.NextCursor; cursor == "" {
				return keys
			}
		}
		t.Fatal("cursor must end")
		return nil
	}
	assert.Equal(t, []string{"D1/" + at(22), "C1/" + at(11), "C1/" + at(10)},
		pages("messages", "list", "--contains", "REPLY", "--limit", "1"))
	assert.Equal(t, []string{"D1/" + at(22), "C1/" + at(10)},
		pages("messages", "list", "--contains", "reply", "--user", "name-U0SELF", "--limit", "1"))
	assert.Equal(t, []string{"D1/" + at(22), "C1/" + at(11)},
		pages("messages", "list", "--contains", "reply", "--since", at(11), "--limit", "1"))
	assert.Equal(t, []string{"C1/" + at(11), "C1/" + at(10)},
		pages("messages", "history", "C1", "--replies", "--contains", "reply", "--limit", "1"))
	assert.Equal(t, []string{"C1/" + at(3), "C1/" + at(2), "C1/" + at(1)},
		pages("messages", "history", "C1", "--contains", "<@U0SELF>", "--since", at(1), "--until", at(3), "--limit", "2"),
		"mention markup is literal text")

	var first wire.MessageList
	e.run("messages", "history", "C1", "--contains", "hello", "--limit", "1").decode(t, &first)
	require.NotEmpty(t, first.NextCursor)
	r := e.run("messages", "history", "C1", "--contains", "hell", "--cursor", first.NextCursor)
	assert.Equal(t, 2, r.code, "a changed filter cannot resume a page")
	assert.Empty(t, r.stdout)
}
