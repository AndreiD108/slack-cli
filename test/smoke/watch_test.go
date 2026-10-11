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

func subscribeWatch(t *testing.T, l *harness.Lane, ctx context.Context, conversation string) *harness.Stream {
	t.Helper()
	s := l.Stream("watch", "--conversation", conversation, "--kinds", "messages,reactions")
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
	assert.Equal(t, conversation, sub.Filter.Conversations[0].ID)
	return s
}

func assertWatchPostAndReaction(t *testing.T, ctx context.Context, s *harness.Stream, conversation, ts string) {
	t.Helper()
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
		if ev.Kind == wire.WatchEvent && ev.TS == ts {
			assert.Equal(t, conversation, ev.Conversation)
			require.NotNil(t, ev.Message, "the event carries the stored message")
			assert.Equal(t, ts, ev.Message.TS)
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
