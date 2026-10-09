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

// TestMonitoring posts an alert card to a run-id channel, overrides the
// channel to monitoring, and finds the card's title through
// `search --monitoring` only; `conversations get` shows the override, and
// auto returns the channel to the joined tier.
func TestMonitoring(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	name := l.RunID.Name("alerts")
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

	word := "alrt" + string(l.RunID)[strings.LastIndex(string(l.RunID), "-")+1:]
	card, err := json.Marshal([]map[string]any{{
		"title": "[FIRING] " + word, "text": "p99 above 2s for 5m", "fallback": word, "color": "danger",
		"fields": []map[string]any{{"title": "severity", "value": "page", "short": true}},
	}})
	require.NoError(t, err)
	posted, err := l.SlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": id, "text": "", "attachments": string(card)})
	require.NoError(t, err)
	var msg struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(posted, &msg))
	require.NotEmpty(t, msg.TS)

	var res wire.SearchResult
	require.Eventually(t, func() bool {
		decodeDoc(t, l, &res, "search", word)
		return isSubset([]string{msg.TS}, hitTS(res))
	}, 2*time.Minute, 2*time.Second, "the card title never became searchable in the joined tier")
	assert.Equal(t, []string{wire.TierJoined}, res.Tiers)
	assert.Equal(t, wire.SearchNoMatch, searchDoc(t, l, word, "--monitoring").Status, "nothing monitoring yet")

	var conv wire.ConversationReply
	decodeDoc(t, l, &conv, "conversations", "monitoring", id, "on")
	l.Cleanup("monitoring auto "+id, func(ctx context.Context) error {
		_, err := l.Exec(ctx, "conversations", "monitoring", id, "auto")
		return err
	})
	assert.True(t, conv.Conversation.Monitoring)
	assert.Equal(t, wire.MonitoringOn, conv.Conversation.MonitoringOverride)
	decodeDoc(t, l, &conv, "conversations", "get", id)
	assert.True(t, conv.Conversation.Monitoring, "conversations get shows the effective value")

	require.Eventually(t, func() bool {
		res = searchDoc(t, l, word, "--monitoring")
		return isSubset([]string{msg.TS}, hitTS(res))
	}, 2*time.Minute, 2*time.Second, "the chunks never moved to the monitoring tier")
	assert.Equal(t, []string{wire.TierMonitoring}, res.Tiers)
	assert.Equal(t, wire.SearchNoMatch, searchDoc(t, l, word).Status, "default search leaves the monitoring tier out")
	assert.Equal(t, []string{wire.TierJoined}, searchDoc(t, l, word).Tiers)
	assert.Equal(t, 2, l.Run("search", word, "--monitoring", "--include-unjoined").Exit, "the two flags do not combine")
	assert.Equal(t, 2, l.Run("conversations", "monitoring", id, "on", "--consent-code", "x").Exit, "a local setting takes no consent code")

	var reset wire.ConversationReply
	decodeDoc(t, l, &reset, "conversations", "monitoring", id, "auto")
	assert.False(t, reset.Conversation.Monitoring, "one card is far below the rule's minimum")
	assert.Empty(t, reset.Conversation.MonitoringOverride)
	require.Eventually(t, func() bool {
		return isSubset([]string{msg.TS}, hitTS(searchDoc(t, l, word)))
	}, 2*time.Minute, 2*time.Second, "the chunks never moved back to the joined tier")
}

func searchDoc(t *testing.T, l *harness.Lane, args ...string) wire.SearchResult {
	t.Helper()
	var res wire.SearchResult
	decodeDoc(t, l, &res, append([]string{"search"}, args...)...)
	return res
}
