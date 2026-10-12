//go:build integration

package search_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Search degrades only while a searched conversation hydrates; an open
// recovery gap after hydration leaves it ok with no freshness.
func TestSearchDegradesOnlyWhileHydrating(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0HYDR", "U0SELF")
	ws.Plan = "std"
	now := time.Now()
	ws.AddUser("U0SELF")
	ws.AddUser("U0PEER")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	ws.Post("C1", fakeslack.SimMessage{TS: fmt.Sprintf("%d.000100", now.Add(-time.Hour).Unix()), User: "U0PEER", Text: "the deploy failed on stage"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	sock := srv.ServeSocket()

	e := startDaemon(t, srv.URL)
	hold := func() func() {
		release := make(chan struct{})
		var once sync.Once
		open := func() { once.Do(func() { close(release) }) }
		t.Cleanup(open)
		srv.Inject("conversations.history", fakeslack.Before(func() { <-release }))
		return open
	}
	releaseHistory := hold()
	consent, err := authreg.NewConsentVerifier(rand.Reader, "code-sim")
	require.NoError(t, err)
	_, err = e.manager.Put(t.Context(), authreg.NewLogin{
		Name: "sim", Workspace: "sim.slack.com", TeamID: "T0HYDR", UserID: "U0SELF",
		XOXC: fakeXOXC, XOXD: fakeXOXD, Consent: consent,
	})
	require.NoError(t, err)
	require.Equal(t, 0, e.run("sync", "enable").code)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))
	require.Eventually(t, func() bool { return e.run("conversations", "get", "C1").code == 0 },
		10*time.Second, 20*time.Millisecond, "C1 listed, so the live message applies")

	live := fmt.Sprintf("%d.000200", time.Now().Unix())
	require.NoError(t, sock.Push(t.Context(), map[string]any{"type": "message", "channel": "C1", "ts": live, "user": "U0PEER", "text": "deploy now"}))
	var r wire.SearchResult
	require.Eventually(t, func() bool {
		r = e.search("deploy")
		return len(r.Results) == 1 && len(r.Footers) == 1 && r.Footers[0].Kind == wire.FooterHydrating
	}, 10*time.Second, 20*time.Millisecond, "the live message is indexed while C1's history is held: %+v", &r)
	assert.Equal(t, wire.SearchDegraded, r.Status)
	assert.Equal(t, []string{"C1"}, r.Footers[0].Conversations)
	require.Len(t, r.Freshness, 1)
	assert.Equal(t, wire.FreshHydrating, r.Freshness[0].State)
	assert.Equal(t, "C1", r.Freshness[0].Conversation)

	releaseHistory()
	require.Eventually(t, func() bool {
		r = e.search("deploy")
		return r.Status == wire.SearchOK && len(r.Freshness) == 0
	}, 10*time.Second, 20*time.Millisecond, "C1 hydrated: ok with no freshness: %+v", &r)

	hold()
	sock.Drop()
	require.Eventually(t, func() bool {
		out := e.run("sync", "status")
		var st wire.SyncStatus
		return out.code == 0 && json.Unmarshal([]byte(out.stdout), &st) == nil && len(st.Logins) == 1 && st.Logins[0].Feed.Reconciling > 0
	}, 10*time.Second, 20*time.Millisecond, "the drop leaves C1 waiting for reconcile")
	r = e.search("deploy")
	assert.Equal(t, wire.SearchOK, r.Status, "an open recovery gap does not degrade search")
	assert.Empty(t, r.Footers)
	assert.Empty(t, r.Freshness)
}
