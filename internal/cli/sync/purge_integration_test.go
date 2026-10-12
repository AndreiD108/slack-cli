//go:build integration

package sync_test

import (
	"context"
	"fmt"
	gosync "sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestPurgeDeletesBelowTheFloorsAndSyncResumes(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0PRG", "U0PRG")
	ws.Plan = "std"
	now := time.Now()
	day := 24 * time.Hour
	ts := func(at time.Time, seq int) string { return fmt.Sprintf("%d.%06d", at.Unix(), seq) }
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-400 * day).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "elsewhere", Kind: "channel", Created: now.Add(-400 * day).Unix()})
	for i := range 5 {
		ws.Post("C1", fakeslack.SimMessage{TS: ts(now.Add(-time.Hour), i), User: "U0PRG", Text: "recent"})
		ws.Post("C1", fakeslack.SimMessage{TS: ts(now.Add(-40*day), i), User: "U0PRG", Text: "inside sixty days"})
		ws.Post("C1", fakeslack.SimMessage{TS: ts(now.Add(-90*day), i), User: "U0PRG", Text: fmt.Sprintf("zebracrossing old %d", i)})
		ws.Post("C2", fakeslack.SimMessage{TS: ts(now.Add(-2*day), i), User: "U0PRG", Text: "unjoined"})
	}
	parent := ts(now.Add(-100*day), 9)
	reply := ts(now.Add(-time.Minute), 9)
	ws.Post("C1", fakeslack.SimMessage{TS: parent, User: "U0PRG", Text: "old parent"})
	ws.Reply("C1", parent, fakeslack.SimMessage{TS: reply, User: "U0PRG", Text: "recent reply"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0PRG", "U0PRG", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable", "--history-days", "120").code)
	idle := func(messages int64) wire.SyncLogin {
		var sim wire.SyncLogin
		require.Eventually(t, func() bool {
			sim = e.status(t, "--login", "sim").Logins[0]
			return sim.State == wire.SyncIdle && sim.Messages == messages
		}, 15*time.Second, 20*time.Millisecond, "messages %d", sim.Messages)
		return sim
	}
	idle(22)
	matches := func() int { return len(e.run("search", "zebracrossing").doc(t)["results"].([]any)) }
	require.Eventually(t, func() bool { return matches() > 0 }, 10*time.Second, 20*time.Millisecond, "old text is indexed")

	watched := make(chan result, 1)
	go func() { watched <- e.run("watch", "--conversation", "C1") }()
	time.Sleep(200 * time.Millisecond)
	before := len(e.historyCalls("C1", srv))

	doc := e.run("sync", "enable", "--history-days", "60", "--unjoined-history-days", "0", "--purge", "--consent-code", "code-sim").doc(t)
	purge := doc["purge"].(map[string]any)
	assert.Equal(t, "done", purge["state"])
	assert.InDelta(t, 10, purge["messages_deleted"], 0, "the 90-day messages and every unjoined one")
	assert.InDelta(t, 1, purge["threads_kept"], 0, "the old parent with a recent reply")
	assert.GreaterOrEqual(t, purge["bytes_reclaimed"].(float64), float64(0))

	select {
	case w := <-watched:
		assert.Equal(t, 8, w.code, "a watch ends, or is refused, with class daemon while the purge runs")
		assert.Contains(t, w.stderr, "archive purge in progress")
	case <-time.After(10 * time.Second):
		t.Fatal("the watch did not end when the purge closed the daemon")
	}

	assert.Zero(t, matches(), "purged text leaves search")
	history := e.run("messages", "history", "C1", "--limit", "100").doc(t)
	assert.NotContains(t, fmt.Sprint(history), "zebracrossing")
	assert.Contains(t, fmt.Sprint(e.run("threads", "replies", "C1", parent).doc(t)), "recent reply", "the kept thread is whole")

	sim := idle(12)
	assert.Equal(t, wire.SyncSegment{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 1, Capped: 1}}, lastSegment(sim))
	assert.Nil(t, sim.Purge, "the reply carried the result")
	for _, c := range e.historyCalls("C1", srv)[before:] {
		assert.NotEmpty(t, c, "after the purge, history is read only from a gap's start, never from the top again")
	}

	again := e.run("sync", "enable", "--purge", "--consent-code", "code-sim").doc(t)["purge"].(map[string]any)
	assert.InDelta(t, 0, again["messages_deleted"], 0, "unchanged settings delete nothing more")
	idle(12)
}

func TestPurgeMidCrawlDrainsTheFeedAndInbox(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0MID", "U0MID")
	ws.Plan = "std"
	now := time.Now()
	day := 24 * time.Hour
	ts := func(at time.Time, seq int) string { return fmt.Sprintf("%d.%06d", at.Unix(), seq) }
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-400 * day).Unix()})
	var purged []string
	for i := range 5 {
		ws.Post("C1", fakeslack.SimMessage{TS: ts(now.Add(-time.Hour), i), User: "U0MID", Text: "recent"})
		ws.Post("C1", fakeslack.SimMessage{TS: ts(now.Add(-40*day), i), User: "U0MID", Text: "inside sixty days"})
		purged = append(purged, ts(now.Add(-90*day), i))
		ws.Post("C1", fakeslack.SimMessage{TS: purged[i], User: "U0MID", Text: fmt.Sprintf("zebracrossing old %d", i)})
	}
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	sock := srv.ServeSocket()

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0MID", "U0MID", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable", "--history-days", "120").code)
	connected := func(n int) {
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		require.NoError(t, sock.WaitConnected(ctx, n))
	}
	connected(1)
	idle := func(messages int64) {
		var sim wire.SyncLogin
		require.Eventually(t, func() bool {
			sim = e.status(t, "--login", "sim").Logins[0]
			return sim.State == wire.SyncIdle && sim.Messages == messages
		}, 15*time.Second, 20*time.Millisecond, "messages %d", sim.Messages)
	}
	idle(15)

	e.run("inbox", "create", "box", "--since", "2000-01-01").doc(t)
	batch := e.run("inbox", "read", "box").doc(t)
	require.NotEmpty(t, batch["batch_id"])
	require.Contains(t, fmt.Sprint(batch["items"]), purged[0], "the pending batch holds a message the purge deletes")

	hold := func(method string) (entered chan struct{}, release func()) {
		entered, held := make(chan struct{}, 1), make(chan struct{})
		var once gosync.Once
		release = func() { once.Do(func() { close(held) }) }
		t.Cleanup(release)
		srv.Inject(method, fakeslack.Before(func() { entered <- struct{}{}; <-held }))
		return entered, release
	}
	reached := func(entered chan struct{}, what string) {
		select {
		case <-entered:
		case <-time.After(10 * time.Second):
			t.Fatal(what)
		}
	}

	crawling, releasePage := hold("conversations.history")
	ws.AddConversation(fakeslack.SimConversation{ID: "C3", Name: "joined-later", Kind: "channel", Member: true, Created: now.Add(-400 * day).Unix()})
	for i := range 3 {
		ws.Post("C3", fakeslack.SimMessage{TS: ts(now.Add(-2*time.Hour), i), User: "U0MID", Text: "later recent"})
		ws.Post("C3", fakeslack.SimMessage{TS: ts(now.Add(-40*day), 10+i), User: "U0MID", Text: "later inside"})
		ws.Post("C3", fakeslack.SimMessage{TS: ts(now.Add(-90*day), 10+i), User: "U0MID", Text: "zebracrossing later old"})
	}
	require.NoError(t, sock.Push(t.Context(), map[string]any{"type": "channel_joined", "channel": map[string]any{
		"id": "C3", "name": "joined-later", "is_channel": true, "is_member": true, "created": now.Add(-400 * day).Unix(),
	}}))
	reached(crawling, "the joined channel's crawl never asked for history")

	posting, releasePost := hold("chat.postMessage")
	sent := make(chan result, 1)
	go func() {
		sent <- e.run("messages", "send", "C1", "--text", "sent during the purge", "--consent-code", "code-sim")
	}()
	reached(posting, "the send never reached Slack")

	purging := make(chan result, 1)
	go func() {
		purging <- e.run("sync", "enable", "--history-days", "60", "--purge", "--consent-code", "code-sim")
	}()
	require.Eventually(t, func() bool {
		return e.status(t, "--login", "sim").Logins[0].State == wire.SyncPurging
	}, 10*time.Second, 20*time.Millisecond, "sync status stays open and reports the window")
	for _, args := range [][]string{{"messages", "history", "C1"}, {"inbox", "read", "box"}, {"search", "recent"}} {
		f := e.run(args...).failure(t)
		assert.Equal(t, "daemon", f["class"], args)
		assert.Equal(t, "archive purge in progress", f["message"], args)
	}
	select {
	case r := <-purging:
		t.Fatalf("the purge finished while a send was waiting on Slack: %+v", r)
	case <-time.After(300 * time.Millisecond):
	}
	releasePost()
	assert.Equal(t, "C1", e.decodeWithin(t, sent, "the held send")["conversation"])
	purge := e.decodeWithin(t, purging, "the purge with a history page still in flight")["purge"].(map[string]any)
	releasePage()
	assert.Equal(t, "done", purge["state"])
	assert.InDelta(t, 5, purge["messages_deleted"], 0, "C1's 90-day messages; the purge ended C3's crawl step before it stored anything")

	connected(2)
	after := e.run("inbox", "read", "box").doc(t)
	assert.NotEqual(t, batch["batch_id"], after["batch_id"], "the batch that lost members was cleared")
	for _, gone := range purged {
		assert.NotContains(t, fmt.Sprint(after["items"]), gone)
	}

	idle(17)
	for _, conv := range []string{"C1", "C3"} {
		history := fmt.Sprint(e.run("messages", "history", conv, "--limit", "100").doc(t))
		assert.NotContains(t, history, "zebracrossing", conv)
		assert.Contains(t, history, "inside", conv)
	}
	assert.Empty(t, e.run("search", "zebracrossing").doc(t)["results"])
}

// decodeWithin waits for a command started in the background and decodes
// its document.
func (e *env) decodeWithin(t *testing.T, done <-chan result, what string) map[string]any {
	t.Helper()
	select {
	case r := <-done:
		return r.doc(t)
	case <-time.After(30 * time.Second):
		t.Fatalf("%s did not finish", what)
		return nil
	}
}

// historyCalls lists the oldest bound of each conversations.history request
// for conv.
func (e *env) historyCalls(conv string, srv *fakeslack.Server) []string {
	var out []string
	for _, r := range srv.RequestsFor("conversations.history") {
		if r.Form.Get("channel") == conv {
			out = append(out, r.Form.Get("oldest"))
		}
	}
	return out
}
