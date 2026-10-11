//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/test/smoke/harness"
	"github.com/stretchr/testify/require"
)

func testInboxes(t *testing.T) {
	l := harness.NewLane(t)
	waitFeedLive(t, l, l.Doc("auth", "status")["name"].(string))
	name := l.RunID.Name("inbox")
	create := func(name string, args ...string) map[string]any {
		doc := l.Doc(append([]string{"inbox", "create", name}, args...)...)
		l.Cleanup("delete inbox "+name, func(ctx context.Context) error {
			r, err := l.Exec(ctx, "inbox", "delete", name)
			if err != nil && r.Exit != 5 {
				return err
			}
			if r.Exit != 0 && r.Exit != 5 {
				return fmt.Errorf("inbox cleanup exited %d", r.Exit)
			}
			return nil
		})
		return doc["inbox"].(map[string]any)
	}
	a := create(name)
	bname := name + "-replay"
	b := create(bname, "--cursor", a["cursor"].(string))
	require.Equal(t, a["cursor"], b["cursor"])
	channelRaw, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("inbox-channel")})
	require.NoError(t, err)
	var made struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(channelRaw, &made))
	channel := made.Channel.ID
	l.Cleanup("archive inbox channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, channel) })
	require.Eventually(t, func() bool { return l.Run("conversations", "get", channel).Exit == 0 }, time.Minute, time.Second)
	sent := l.Mutate("messages", "send", channel, "--text", "Synthetic inbox lifecycle message")
	l.Mutate("messages", "edit", channel, sent["ts"].(string), "--text", "Synthetic inbox lifecycle edit")
	first := l.Doc("inbox", "get", name)["inbox"].(map[string]any)
	second := l.Doc("inbox", "get", bname)["inbox"].(map[string]any)
	require.GreaterOrEqual(t, first["pending_count"].(float64), float64(2))
	require.GreaterOrEqual(t, second["pending_count"].(float64), float64(2))
	changed := l.Doc("inbox", "update", name, "--event-type", "message_edited")["inbox"].(map[string]any)
	require.Equal(t, a["cursor"], changed["cursor"])
	require.GreaterOrEqual(t, changed["pending_count"].(float64), float64(1))
	var batch map[string]any
	found := false
	for page := 0; page < 100; page++ {
		batch = l.Doc("inbox", "read", name, "--limit", "1000")
		for _, raw := range batch["items"].([]any) {
			event := raw.(map[string]any)
			if event["conversation"] == channel && event["ts"] == sent["ts"] && event["event_type"] == "message_edited" {
				found = true
			}
		}
		if found {
			break
		}
		cursor, ok := batch["ack_cursor"].(string)
		require.True(t, ok, "fixture edit must remain in retained work")
		l.Doc("inbox", "ack", name, "--cursor", cursor)
	}
	require.True(t, found, "fixture edit must appear in a batch")
	require.NoError(t, l.RestartDaemon(t.Context()))
	replay := l.Doc("inbox", "read", name, "--limit", "1")
	require.Equal(t, batch["batch_id"], replay["batch_id"])
	require.Equal(t, batch["ack_cursor"], replay["ack_cursor"])
	ids := func(doc map[string]any) []any {
		var out []any
		for _, raw := range doc["items"].([]any) {
			out = append(out, raw.(map[string]any)["event_id"])
		}
		return out
	}
	require.Equal(t, ids(batch), ids(replay))
	ack := l.Doc("inbox", "ack", name, "--cursor", batch["ack_cursor"].(string))
	require.Equal(t, true, ack["acknowledged"])
	require.NoError(t, l.RestartDaemon(t.Context()))
	duplicate := l.Doc("inbox", "ack", name, "--cursor", batch["ack_cursor"].(string))
	require.Equal(t, ack["cursor"], duplicate["cursor"])
	reset := l.Doc("inbox", "reset", name)["inbox"].(map[string]any)
	require.NotEqual(t, a["generation"], reset["generation"])
	require.Nil(t, reset["last_acknowledged_at"])
	l.Doc("inbox", "delete", name)
	require.GreaterOrEqual(t, l.Doc("inbox", "get", bname)["inbox"].(map[string]any)["pending_count"].(float64), float64(2))
	l.Doc("messages", "get", channel, sent["ts"].(string))
}
