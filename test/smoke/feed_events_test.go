//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// framesOut names a file outside the repo that receives every frame the lane
// saw, to refresh internal/fakeslack/testdata/events by hand after sanitizing.
const framesOut = "SLACK_CLI_SMOKE_FRAMES_OUT"

// TestFeedEventShapesMatchFixtures makes each event kind the feed applies
// happen in a run-id channel and checks that a live frame of every fixture's
// type and subtype carries every key the fixture has, so the sanitized
// fixtures the unit tests apply keep Slack's shape.
func TestFeedEventShapesMatchFixtures(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	call := func(method string, params map[string]string) json.RawMessage {
		t.Helper()
		raw, err := l.SlackCall(t.Context(), method, params)
		require.NoError(t, err, method)
		return raw
	}
	var created struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(call("conversations.create", map[string]string{"name": l.RunID.Name("events")}), &created))
	id := created.Channel.ID
	require.NotEmpty(t, id)
	archived := false
	l.Cleanup("archive channel "+id, func(ctx context.Context) error {
		if archived { // the lane archived it as a member to see the event; redo it without membership
			if _, err := l.SlackCall(ctx, "conversations.unarchive", map[string]string{"channel": id}); err != nil {
				return err
			}
		}
		return l.ArchiveChannel(ctx, id)
	})

	var posted struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(call("chat.postMessage", map[string]string{"channel": id, "text": "smoke events parent"}), &posted))
	var reply struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(call("chat.postMessage", map[string]string{
		"channel": id, "thread_ts": posted.TS, "text": "smoke events reply",
	}), &reply))
	call("reactions.add", map[string]string{"channel": id, "timestamp": posted.TS, "name": "eyes"})
	call("reactions.remove", map[string]string{"channel": id, "timestamp": posted.TS, "name": "eyes"})
	call("chat.update", map[string]string{"channel": id, "ts": posted.TS, "text": "smoke events parent edited"})
	call("chat.delete", map[string]string{"channel": id, "ts": reply.TS})
	call("conversations.rename", map[string]string{"channel": id, "name": l.RunID.Name("events-renamed")})
	call("conversations.archive", map[string]string{"channel": id})
	archived = true

	var frames []json.RawMessage
	require.Eventually(t, func() bool {
		var err error
		frames, err = l.FeedFrames(t.Context())
		require.NoError(t, err)
		return slices.ContainsFunc(frames, func(f json.RawMessage) bool { return frameName(f) == "channel_archive" })
	}, time.Minute, time.Second, "channel_archive never arrived on the feed")
	if out := os.Getenv(framesOut); out != "" {
		b, err := json.MarshalIndent(frames, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(out, b, 0o600))
	}

	fixtures := fakeslack.EventFixtures()
	require.NotEmpty(t, fixtures, "no event fixtures under internal/fakeslack/testdata/events")
	for name, fixture := range fixtures {
		var want map[string]any
		require.NoError(t, json.Unmarshal(fixture, &want), name)
		kind, _, _ := strings.Cut(name, "~") // a ~suffix names one variant of a kind
		var missing []string
		matched := slices.ContainsFunc(frames, func(f json.RawMessage) bool {
			if frameName(f) != kind {
				return false
			}
			var got map[string]any
			if json.Unmarshal(f, &got) != nil {
				return false
			}
			missing = missingKeys(want, got, "")
			return len(missing) == 0
		})
		assert.True(t, matched, "no live %s frame carries every fixture key; last candidate lacked %v", name, missing)
	}
}

// waitFeedLive waits until login's feed is live with every member
// conversation current, and returns that status.
func waitFeedLive(t *testing.T, l *harness.Lane, login string) wire.SyncLogin {
	t.Helper()
	var st wire.SyncLogin
	require.Eventually(t, func() bool {
		st = syncLogin(l, login)
		return st.State == wire.SyncIdle && st.Feed.State == wire.FeedLive && st.Feed.Reconciling == 0
	}, 5*time.Minute, 2*time.Second, "feed of %s never went live with every member conversation current: %+v", login, &st)
	return st
}

// syncLogin reads the login's sync status; a reply that does not decode
// leaves the zero value, so a waiter's condition stays false instead of
// failing the test from the condition's goroutine.
func syncLogin(l *harness.Lane, login string) wire.SyncLogin {
	res, err := l.Exec(l.T.Context(), "sync", "status", "--login", login)
	if err != nil {
		return wire.SyncLogin{}
	}
	var doc wire.SyncStatus
	if err := json.Unmarshal(res.Stdout, &doc); err != nil || len(doc.Logins) != 1 {
		return wire.SyncLogin{}
	}
	return doc.Logins[0]
}

// frameName is a frame's fixture name: its type, then ".subtype" when set.
func frameName(f json.RawMessage) string {
	var head struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
	}
	if json.Unmarshal(f, &head) != nil || head.Subtype == "" {
		return head.Type
	}
	return head.Type + "." + head.Subtype
}

// missingKeys lists the keys of want, nested objects included, that got lacks.
func missingKeys(want, got map[string]any, prefix string) []string {
	var out []string
	for k, w := range want {
		g, ok := got[k]
		if !ok {
			out = append(out, prefix+k)
			continue
		}
		wm, wok := w.(map[string]any)
		gm, gok := g.(map[string]any)
		if wok && gok {
			out = append(out, missingKeys(wm, gm, prefix+k+".")...)
		}
	}
	return out
}
