//go:build integration

package content_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/stretchr/testify/require"
)

func TestWebhookConsentAndDeliveryThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0WEBHOOK", "U0SELF")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: time.Now().Add(-time.Hour).Unix()})
	slack := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(slack.Close)
	slack.ServeWorkspace(ws)
	slack.ServeWrites(ws)
	slack.ServeSocket()
	e := newEnv(t)
	startDaemon(t, e, slack.URL)
	e.put("sim", "T0WEBHOOK", "U0SELF", fakeXOXC, fakeXOXD)
	require.Zero(t, e.run("sync", "enable").code)
	require.Eventually(t, func() bool { return e.run("conversations", "get", "C1").code == 0 }, 5*time.Second, 10*time.Millisecond)
	require.Zero(t, e.run("sync", "disable").code)
	require.Zero(t, e.run("inbox", "create", "sink").code)
	received := make(chan wire.InboxDelivery, 10)
	authz := make(chan string, 10)
	receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b wire.InboxDelivery
		if json.NewDecoder(r.Body).Decode(&b) != nil {
			w.WriteHeader(400)
			return
		}
		received <- b
		authz <- r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"ack_cursor": b.AckCursor})
	}))
	defer receiver.Close()
	args := []string{"inbox", "webhook", "set", "sink", "--url", receiver.URL}
	require.Equal(t, 4, e.run(args...).code)
	require.Equal(t, 4, e.run(append(args, "--consent-code", "wrong")...).code)
	secret := filepath.Join(t.TempDir(), "bearer")
	require.NoError(t, os.WriteFile(secret, []byte("synthetic-bearer\n"), 0o600))
	var config wire.InboxReply
	e.run(append(args, "--bearer-file", secret, "--consent-code", "code-sim")...).decode(t, &config)
	require.Equal(t, 100, config.Inbox.Webhook.BatchSize)
	require.Equal(t, 30, config.Inbox.Webhook.MaxWaitSeconds)
	require.True(t, config.Inbox.Webhook.Authenticated)
	require.Equal(t, 6, e.run("inbox", "read", "sink").code)
	require.Equal(t, 4, e.run(append(args, "--batch-size", "1")...).code)
	e.run(append(args, "--batch-size", "1", "--bearer-file", secret, "--consent-code", "code-sim")...).decode(t, &config)
	require.Zero(t, e.run("inbox", "webhook", "pause", "sink").code)
	var sent wire.MessageWritten
	e.run("messages", "send", "C1", "--text", "synthetic webhook message", "--consent-code", "code-sim").decode(t, &sent)
	require.Empty(t, received)
	require.Equal(t, 6, e.run("inbox", "read", "sink").code)
	require.Zero(t, e.run("inbox", "webhook", "resume", "sink").code)
	var delivered wire.InboxDelivery
	select {
	case delivered = <-received:
	case <-time.After(5 * time.Second):
		t.Fatal("no delivery while sync disabled")
	}
	require.Len(t, delivered.Items, 1)
	require.Equal(t, sent.TS, delivered.Items[0].TS)
	require.Equal(t, "Bearer synthetic-bearer", <-authz)
	require.Eventually(t, func() bool {
		var got wire.InboxReply
		e.run("inbox", "get", "sink").decode(t, &got)
		return got.Inbox.PendingCount == 0 && got.Inbox.Webhook.LastDeliveredAt != nil
	}, 5*time.Second, 10*time.Millisecond)
	require.Zero(t, e.run("inbox", "webhook", "remove", "sink").code)
	require.Zero(t, e.run("inbox", "read", "sink").code)
	require.Equal(t, 2, e.run("inbox", "webhook", "set", "sink", "--url", "http://remote.example/").code)
	for _, flags := range [][]string{{"--batch-size", "0"}, {"--max-wait", "0s"}} {
		require.Equal(t, 2, e.run(append(args, flags...)...).code)
	}
	data, err := json.Marshal(config)
	require.NoError(t, err)
	require.False(t, strings.Contains(string(data), "synthetic-bearer"))
}
