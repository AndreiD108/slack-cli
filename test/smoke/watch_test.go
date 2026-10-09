//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestWatchStreamsPostAndReaction watches the general channel through the
// CLI binary, posts and reacts through the harness, sees both events
// arrive, and interrupts the watch with SIGINT.
func TestWatchStreamsPostAndReaction(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	var general string
	require.NoError(t, openArchive(t, l).QueryRowContext(t.Context(), `SELECT id FROM conversations
		WHERE team_id = ? AND json_extract(raw, '$.is_general') = 1`, harness.TeamID).Scan(&general))

	s := l.Stream("watch", "--conversation", general, "--kinds", "messages,reactions")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	line, err := s.Next(ctx)
	require.NoError(t, err)
	var sub struct {
		Kind string `json:"kind"`
		wire.WatchSubscribedRecord
	}
	require.NoError(t, json.Unmarshal(line, &sub))
	assert.Equal(t, wire.WatchSubscribed, sub.Kind)
	assert.True(t, sub.FeedLive)
	assert.Equal(t, harness.TeamID, sub.TeamID)
	require.Len(t, sub.Filter.Conversations, 1)
	assert.Equal(t, general, sub.Filter.Conversations[0].ID)

	posted, err := l.SlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": general, "text": "smoke watch " + l.RunID.Name("probe")})
	require.NoError(t, err)
	var msg struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(posted, &msg))
	require.NotEmpty(t, msg.TS)
	l.Cleanup("delete watch probe", func(ctx context.Context) error {
		_, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": general, "ts": msg.TS})
		return err
	})
	_, err = l.SlackCall(t.Context(), "reactions.add", map[string]string{"channel": general, "timestamp": msg.TS, "name": "eyes"})
	require.NoError(t, err)

	seen := map[string]bool{}
	for !seen["message"] || !seen["reaction_added"] {
		line, err := s.Next(ctx)
		require.NoError(t, err, "watch never streamed both the post and the reaction")
		var ev struct {
			Kind string `json:"kind"`
			wire.WatchEventRecord
		}
		require.NoError(t, json.Unmarshal(line, &ev))
		require.NotEqual(t, wire.WatchGap, ev.Kind, "no gap while the feed stays live")
		if ev.Kind == wire.WatchEvent && ev.TS == msg.TS {
			assert.Equal(t, general, ev.Conversation)
			require.NotNil(t, ev.Message, "the event carries the stored message")
			assert.Equal(t, msg.TS, ev.Message.TS)
			if ev.Type == "reaction_added" {
				assert.Equal(t, []wire.Reaction{{Name: "eyes", Count: 1}}, ev.Message.Reactions)
			}
			seen[ev.Type] = true
		}
	}

	code, stderr, err := s.Interrupt(10 * time.Second)
	require.NoError(t, err)
	assert.Equal(t, 130, code, stderr)
	assert.Contains(t, stderr, `"class":"canceled"`)
}
