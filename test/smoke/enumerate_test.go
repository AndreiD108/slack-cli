//go:build smoke

package smoke

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testReadEnumeration(t *testing.T, l *harness.Lane, conversation, parent, reply, author string) {
	t.Helper()
	args := []string{"messages", "list", "--user", author, "--type", "channel", "--joined", "--since", reply, "--until", reply}
	var page wire.MessageList
	decodeDoc(t, l, &page, args...)
	require.Len(t, page.Items, 1)
	assert.Equal(t, conversation, page.Items[0].Conversation)
	assert.Equal(t, reply, page.Items[0].TS)
	assert.Equal(t, parent, page.Items[0].ThreadTS, "reply included despite parent before the date window")
	assertPendingOnly(t, page.Freshness)
	assert.NotContains(t, freshnessConversations(page.Freshness), conversation, "the current conversation has no block")
	for _, filter := range [][]string{{"--unjoined", "--type", "channel"}, {"--joined", "--type", "dm"}} {
		var empty wire.MessageList
		filtered := []string{"messages", "list", "--user", author, "--since", reply, "--until", reply}
		decodeDoc(t, l, &empty, append(filtered, filter...)...)
		assert.Empty(t, empty.Items)
		assertPendingOnly(t, empty.Freshness)
	}
}

// assertPendingOnly checks that every block names one of the two states a
// reply still reports: a scope being fetched or the login's sync off.
func assertPendingOnly(t *testing.T, blocks []wire.Freshness) {
	t.Helper()
	for _, f := range blocks {
		if f.Scope == wire.ScopeLogin {
			assert.Equal(t, wire.FreshStale, f.State, "%+v", f)
			continue
		}
		assert.Equal(t, wire.FreshHydrating, f.State, "%+v", f)
	}
}
