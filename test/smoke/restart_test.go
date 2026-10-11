//go:build smoke

package smoke

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func waitSearchOK(t *testing.T, l *harness.Lane, word string) wire.SearchResult {
	t.Helper()
	var res wire.SearchResult
	require.Eventually(t, func() bool {
		res = wire.SearchResult{}
		decodeDoc(t, l, &res, "search", word)
		return res.Status == wire.SearchOK
	}, 2*time.Minute, 2*time.Second, "search never returned an ok status: %+v", &res)
	return res
}

func assertSearchRecovered(t *testing.T, l *harness.Lane, word, conversation string, restarted time.Time) {
	t.Helper()
	res := waitSearchOK(t, l, word)
	assert.Empty(t, res.Footers)
	raw, err := json.Marshal(l.Doc("search", word))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"gaps"`)
	assert.NotContains(t, string(raw), `"gap_before"`)
	require.Contains(t, freshnessConversations(res), conversation)
	for _, f := range res.Freshness {
		assert.Equal(t, wire.FreshCurrent, f.State, f.Conversation)
		assert.False(t, f.GapPending, f.Conversation)
		reconciled, err := time.Parse(time.RFC3339, f.ReconciledAt)
		require.NoError(t, err, f.Conversation)
		assert.False(t, reconciled.Before(restarted), "%s reconciled after the restart: %s", f.Conversation, f.ReconciledAt)
	}
}
