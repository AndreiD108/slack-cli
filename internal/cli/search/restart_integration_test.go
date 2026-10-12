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

// A daemon restart leaves no lasting mark: the startup gap is reconciled,
// every conversation turns current again, and search reports ok with no
// footer and no record of the outage.
func TestSearchIsOKAfterRestart(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0RSTR", "U0SELF")
	ws.Plan = "std"
	now := time.Now()
	ws.AddUser("U0SELF")
	ws.AddUser("U0PEER")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U0PEER"})
	base := now.Add(-time.Hour).Unix()
	at := func(i int) string { return fmt.Sprintf("%d.%06d", base+int64(i), 100) }
	ws.Post("C1", fakeslack.SimMessage{TS: at(0), User: "U0PEER", Text: "the deploy failed on stage"})
	ws.Post("D1", fakeslack.SimMessage{TS: at(1), User: "U0PEER", Text: "can you deploy later"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	sock := srv.ServeSocket()

	e := startDaemon(t, srv.URL)
	consent, err := authreg.NewConsentVerifier(rand.Reader, "code-sim")
	require.NoError(t, err)
	_, err = e.manager.Put(t.Context(), authreg.NewLogin{
		Name: "sim", Workspace: "sim.slack.com", TeamID: "T0RSTR", UserID: "U0SELF",
		XOXC: fakeXOXC, XOXD: fakeXOXD, Consent: consent,
	})
	require.NoError(t, err)
	require.Equal(t, 0, e.run("sync", "enable").code)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))
	require.Eventually(t, func() bool {
		r := e.search("deploy")
		for _, f := range r.Freshness {
			if f.State != wire.FreshCurrent {
				return false
			}
		}
		return r.Status == wire.SearchOK && len(r.Results) == 2
	}, 30*time.Second, 20*time.Millisecond, "synced, current, and indexed before the restart")

	e.stop()
	missed := fmt.Sprintf("%d.000200", time.Now().Unix())
	ws.Post("C1", fakeslack.SimMessage{TS: missed, User: "U0PEER", Text: "deploy again while the daemon was down"})
	restarted := time.Now().Truncate(time.Second)
	e.start()
	ctx, cancel = context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 2))

	var r wire.SearchResult
	var raw string
	require.Eventually(t, func() bool {
		out := e.run("search", "deploy")
		require.Equal(t, 0, out.code, out.stderr)
		raw = out.stdout
		r = wire.SearchResult{}
		require.NoError(t, json.Unmarshal([]byte(raw), &r))
		for _, f := range r.Freshness {
			if f.State != wire.FreshCurrent {
				return false
			}
		}
		return r.Status == wire.SearchOK && len(r.Results) == 2
	}, 30*time.Second, 20*time.Millisecond, "the startup gap is reconciled and search is ok again: %+v", r)
	assert.Empty(t, r.Footers, "a reconciled outage is not a reason for degraded")
	var doc map[string]json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(raw), &doc))
	assert.NotContains(t, doc, "gaps")
	require.Len(t, r.Freshness, 2)
	for _, f := range r.Freshness {
		assert.Equal(t, wire.FreshCurrent, f.State, f.Conversation)
		assert.False(t, f.GapPending, f.Conversation)
		reconciled, err := time.Parse(time.RFC3339, f.ReconciledAt)
		require.NoError(t, err, f.Conversation)
		assert.False(t, reconciled.Before(restarted), "%s was reconciled after the restart: %s", f.Conversation, f.ReconciledAt)
	}
	var texts []string
	for _, c := range r.Results {
		for _, w := range c.Weeks {
			for _, d := range w.Days {
				for _, u := range d.Units {
					for _, m := range u.Messages {
						texts = append(texts, m.Text)
					}
				}
			}
		}
	}
	assert.Contains(t, texts, "deploy again while the daemon was down")
}
