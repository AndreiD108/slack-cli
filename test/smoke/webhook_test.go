//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
	"github.com/stretchr/testify/require"
)

func testInboxWebhooks(t *testing.T) {
	l := harness.NewLane(t)
	waitFeedLive(t, l, l.Doc("auth", "status")["name"].(string))
	raw, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("webhook-channel")})
	require.NoError(t, err)
	var made struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(raw, &made))
	channel := made.Channel.ID
	l.Cleanup("archive webhook channel", func(ctx context.Context) error { return l.ArchiveChannel(ctx, channel) })
	require.Eventually(t, func() bool { return l.Run("conversations", "get", channel).Exit == 0 }, time.Minute, time.Second)
	name := l.RunID.Name("webhook")
	l.Doc("inbox", "create", name, "--event-type", "message_created,reaction_added")
	l.Cleanup("delete webhook inbox", func(ctx context.Context) error {
		r, err := l.Exec(ctx, "inbox", "delete", name)
		if err != nil && r.Exit != 5 {
			return err
		}
		if r.Exit != 0 && r.Exit != 5 {
			return fmt.Errorf("inbox cleanup exited %d", r.Exit)
		}
		return nil
	})
	var accept atomic.Bool
	firstRequests, secondRequests := make(chan []byte, 100), make(chan []byte, 100)
	receiver := func(out chan<- []byte) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			body, err := io.ReadAll(r.Body)
			if err != nil {
				w.WriteHeader(400)
				return
			}
			var b wire.InboxDelivery
			if json.Unmarshal(body, &b) != nil {
				w.WriteHeader(400)
				return
			}
			fixture := false
			for _, e := range b.Items {
				if e.Conversation == channel {
					fixture = true
				}
			}
			if fixture {
				select {
				case out <- body:
				default:
				}
				if !accept.Load() {
					w.WriteHeader(503)
					return
				}
			}
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
		}
	}
	first := httptest.NewServer(receiver(firstRequests))
	defer first.Close()
	second := httptest.NewServer(receiver(secondRequests))
	defer second.Close()
	l.Mutate("inbox", "webhook", "set", name, "--url", first.URL, "--batch-size", "1", "--max-wait", "1s")
	sent := l.Mutate("messages", "send", channel, "--text", "Synthetic durable webhook delivery")
	l.Mutate("reactions", "add", channel, sent["ts"].(string), "eyes")
	next := func(ch <-chan []byte) []byte {
		select {
		case b := <-ch:
			return b
		case <-time.After(time.Minute):
			t.Fatal("fixture webhook delivery did not arrive")
			return nil
		}
	}
	payload := next(firstRequests)
	require.NoError(t, l.RestartDaemon(t.Context()))
	retry := next(firstRequests)
	require.Equal(t, payload, retry)
	l.Mutate("inbox", "webhook", "set", name, "--url", second.URL, "--batch-size", "1", "--max-wait", "1s")
	replaced := next(secondRequests)
	require.Equal(t, payload, replaced)
	accept.Store(true)
	foundCreation, foundReaction := false, false
	deadline := time.After(time.Minute)
	for !foundCreation || !foundReaction {
		select {
		case body := <-secondRequests:
			var b wire.InboxDelivery
			require.NoError(t, json.Unmarshal(body, &b))
			for _, event := range b.Items {
				if event.Conversation == channel && event.TS == sent["ts"] {
					foundCreation = foundCreation || event.EventType == "message_created"
					foundReaction = foundReaction || event.EventType == "reaction_added"
				}
			}
		case <-deadline:
			t.Fatal("fixture creation and reaction were not both delivered")
		}
	}
	l.Doc("inbox", "webhook", "remove", name)
	require.Zero(t, l.Run("inbox", "read", name).Exit)
}
