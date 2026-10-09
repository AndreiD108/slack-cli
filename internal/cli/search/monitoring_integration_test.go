//go:build integration

package search_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// TestMonitoringThroughDaemon: a joined channel of card-only bot posts is
// classified monitoring once indexed; default search skips it, --monitoring
// finds an alert by its card title, and the override moves it back.
func TestMonitoringThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0MON", "U0SELF")
	ws.Plan = "std"
	now := time.Now()
	ws.AddUser("U0SELF")
	ws.AddUser("U0PEER")
	ws.AddUser("U0BOT")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "CA", Name: "alerts", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	base := now.Add(-2 * time.Hour).Unix()
	at := func(i int) string { return fmt.Sprintf("%d.%06d", base+int64(i), 100) }
	ws.Post("C1", fakeslack.SimMessage{TS: at(0), User: "U0PEER", Text: "the checkout latency incident is over"})
	for i := range 120 {
		ws.Post("CA", fakeslack.SimMessage{
			TS: at(10 + i), User: "U0BOT", BotID: "B0ALERT",
			Attachments: []map[string]any{fakeslack.Card(
				fmt.Sprintf("[FIRING] CheckoutLatencyHigh %d", i), "p99 above 2s for 5m",
				map[string]string{"severity": "page", "service": "checkout"})},
		})
	}
	ws.Post("CA", fakeslack.SimMessage{TS: at(200), User: "U0PEER", Text: "silenced the pager for the night"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	sock := srv.ServeSocket()

	e := startDaemon(t, srv.URL)
	consent, err := authreg.NewConsentVerifier(rand.Reader, "code-sim")
	require.NoError(t, err)
	_, err = e.manager.Put(t.Context(), authreg.NewLogin{
		Name: "sim", Workspace: "sim.slack.com", TeamID: "T0MON", UserID: "U0SELF",
		XOXC: fakeXOXC, XOXD: fakeXOXD, Consent: consent,
	})
	require.NoError(t, err)
	require.Equal(t, 0, e.run("sync", "enable").code)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))

	// conversation reads CA; until the directory sync stores it the read is
	// not_found and the zero record comes back.
	conversation := func() wire.Conversation {
		r := e.run("conversations", "get", "CA")
		if r.code != 0 {
			return wire.Conversation{}
		}
		var out wire.ConversationReply
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &out), r.stdout)
		return out.Conversation
	}
	require.Eventually(t, func() bool { return conversation().Monitoring }, 60*time.Second, 50*time.Millisecond,
		"a channel of bot cards classifies monitoring once indexed")
	assert.Empty(t, conversation().MonitoringOverride, "the rule decided, not an override")

	var r wire.SearchResult
	require.Eventually(t, func() bool {
		r = e.search("checkout")
		return r.Status == wire.SearchOK
	}, 30*time.Second, 50*time.Millisecond)
	assert.Equal(t, []string{"C1"}, resultIDs(r), "default search leaves the monitoring channel out")
	assert.Equal(t, []string{wire.TierJoined}, r.Tiers)

	r = e.search("CheckoutLatencyHigh", "--monitoring")
	assert.Equal(t, wire.SearchOK, r.Status)
	assert.Equal(t, []string{"CA"}, resultIDs(r), "an alert's card title is indexed")
	assert.Equal(t, []string{wire.TierMonitoring}, r.Tiers)
	notMonitoring := e.run("search", "checkout", "--monitoring", "--channel", "#general")
	assert.Equal(t, 2, notMonitoring.code, "naming a conversation outside the monitoring tier is usage")
	assert.Contains(t, notMonitoring.stderr, "conversations monitoring C1 on")
	assert.Equal(t, []string{"CA"}, resultIDs(e.search("pager", "--monitoring")),
		"the few human messages of a monitoring channel go with it")
	assert.Equal(t, []string{"CA"}, resultIDs(e.search("service", "--monitoring", "--user", "U0PEER", "--user", "U0BOT")),
		"a card field label matches")
	assert.Equal(t, []string{"CA"}, resultIDs(e.search("checkout", "--channel", "#alerts")),
		"a named monitoring channel is searched without the flag")

	both := e.run("search", "x", "--monitoring", "--include-unjoined")
	assert.Equal(t, 2, both.code, "monitoring with include-unjoined is usage")

	off := e.run("conversations", "monitoring", "#alerts", "off")
	require.Equal(t, 0, off.code, off.stderr)
	var reply wire.ConversationReply
	require.NoError(t, json.Unmarshal([]byte(off.stdout), &reply))
	assert.False(t, reply.Conversation.Monitoring)
	assert.Equal(t, wire.MonitoringOff, reply.Conversation.MonitoringOverride)
	require.Eventually(t, func() bool {
		return len(resultIDs(e.search("CheckoutLatencyHigh"))) == 1
	}, 30*time.Second, 50*time.Millisecond, "off moves the chunks to the joined tier")
	assert.Empty(t, resultIDs(e.search("CheckoutLatencyHigh", "--monitoring")))

	bad := e.run("conversations", "monitoring", "#alerts", "maybe")
	assert.Equal(t, 2, bad.code)
	withConsent := e.run("conversations", "monitoring", "#alerts", "auto", "--consent-code", "x")
	assert.Equal(t, 2, withConsent.code, "a local setting takes no consent code")

	auto := e.run("conversations", "monitoring", "CA", "auto")
	require.Equal(t, 0, auto.code, auto.stderr)
	var reset wire.ConversationReply
	require.NoError(t, json.Unmarshal([]byte(auto.stdout), &reset))
	assert.True(t, reset.Conversation.Monitoring, "auto returns to the rule's result")
	assert.Empty(t, reset.Conversation.MonitoringOverride)
}
