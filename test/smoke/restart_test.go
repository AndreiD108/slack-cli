//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestRestart posts a run-unique word to a run-id channel, searches it until
// the result is ok, then restarts the run's daemon as a service restart
// would. Once the feed is live again the same search is ok: every searched
// conversation was reconciled after the restart, nothing is degraded, and
// the reply carries no record of the downtime.
func TestRestart(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	name := l.RunID.Name("restart")
	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": name})
	require.NoError(t, err)
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(created, &channel))
	id := channel.Channel.ID
	require.NotEmpty(t, id)
	l.Cleanup("archive channel "+id, func(ctx context.Context) error {
		_, err := l.SlackCall(ctx, "conversations.archive", map[string]string{"channel": id})
		return err
	})
	word := "rstrt" + string(l.RunID)[strings.LastIndex(string(l.RunID), "-")+1:]
	_, err = l.SlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": id, "text": "smoke restart " + word})
	require.NoError(t, err)

	var res wire.SearchResult
	require.Eventually(t, func() bool {
		res = wire.SearchResult{}
		decodeDoc(t, l, &res, "search", word)
		return res.Status == wire.SearchOK
	}, 2*time.Minute, 2*time.Second, "the posted message never became searchable with an ok status: %+v", res)

	restarted := time.Now().Truncate(time.Second)
	require.NoError(t, l.RestartDaemon(t.Context()), l.DaemonLog())
	waitFeedLive(t, l, login)

	require.Eventually(t, func() bool {
		res = wire.SearchResult{}
		decodeDoc(t, l, &res, "search", word)
		return res.Status == wire.SearchOK
	}, 2*time.Minute, 2*time.Second, "search did not return to ok after the restart: %+v", res)
	assert.Empty(t, res.Footers)
	raw, err := json.Marshal(l.Doc("search", word))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), `"gaps"`)
	assert.NotContains(t, string(raw), `"gap_before"`)
	require.Contains(t, freshnessConversations(res), id)
	for _, f := range res.Freshness {
		assert.Equal(t, wire.FreshCurrent, f.State, f.Conversation)
		assert.False(t, f.GapPending, f.Conversation)
		reconciled, err := time.Parse(time.RFC3339, f.ReconciledAt)
		require.NoError(t, err, f.Conversation)
		assert.False(t, reconciled.Before(restarted), "%s reconciled after the restart: %s", f.Conversation, f.ReconciledAt)
	}
}
