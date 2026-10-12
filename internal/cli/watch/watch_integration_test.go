//go:build integration

package watch_test

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-watch"
	fakeXOXD = "xoxd-Watch/Cookie=="
)

// startDaemon runs the real daemon on e's paths over slackURL with b as its
// bus; stop ends it and waits.
func startDaemon(t *testing.T, e *env, slackURL string, b *bus.Bus) (stop func()) {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	e.paths.Socket = filepath.Join(sockDir, "d.sock")
	e.manager = authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: e.paths.ConfigDir}))
	t.Setenv(config.EnvSocket, e.paths.Socket)
	t.Setenv(config.EnvConfigDir, e.paths.ConfigDir)
	t.Setenv(config.EnvDataDir, e.paths.DataDir)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Options{
			Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Bus: b,
			NewClient: func(o slackapi.Options) *slackapi.Client {
				o.BaseURL, o.Interval = slackURL, time.Millisecond
				return slackapi.New(o)
			},
		})
	}()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			select {
			case err := <-done:
				require.NoError(t, err)
			case <-time.After(10 * time.Second):
				t.Error("daemon did not stop")
			}
		})
	}
	t.Cleanup(stop)
	require.Eventually(t, func() bool { _, err := os.Stat(e.paths.Socket); return err == nil }, 5*time.Second, 10*time.Millisecond)
	return stop
}

// rec is any watch record.
type rec struct {
	Kind         string           `json:"kind"`
	Type         string           `json:"type"`
	Group        string           `json:"group"`
	Conversation string           `json:"conversation"`
	ThreadTS     string           `json:"thread_ts"`
	TS           string           `json:"ts"`
	Reason       string           `json:"reason"`
	Dropped      int              `json:"dropped"`
	FeedLive     bool             `json:"feed_live"`
	Filter       wire.WatchFilter `json:"filter"`
	Message      json.RawMessage  `json:"message"` // an event's stored message; a closing record's text
	Member       string           `json:"member"`
	Payload      json.RawMessage  `json:"payload"`
}

// watcher is one raw watch stream read in the background.
type watcher struct {
	cancel context.CancelFunc
	done   chan error
	mu     sync.Mutex
	recs   []rec
}

// watch opens a stream for login "sim"; with gate set, the reader stops at
// the first event until gate closes.
func watch(t *testing.T, e *env, q url.Values, gate chan struct{}) *watcher {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	w := &watcher{cancel: cancel, done: make(chan error, 1)}
	t.Cleanup(cancel)
	path := wire.PathWatch + "?" + q.Encode()
	go func() {
		w.done <- client.New(e.paths.Socket).Stream(ctx, client.Call{Method: http.MethodGet, Path: path, Login: "sim"}, func(line []byte) error {
			var r rec
			if err := json.Unmarshal(line, &r); err != nil {
				return err
			}
			if r.Kind == wire.WatchEvent && gate != nil {
				<-gate
				gate = nil
			}
			w.mu.Lock()
			w.recs = append(w.recs, r)
			w.mu.Unlock()
			return nil
		})
	}()
	w.until(t, "subscribed", func(rs []rec) bool { return len(rs) > 0 })
	require.Equal(t, wire.WatchSubscribed, w.records()[0].Kind)
	return w
}

func (w *watcher) records() []rec {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]rec(nil), w.recs...)
}

func (w *watcher) until(t *testing.T, what string, ok func([]rec) bool) {
	t.Helper()
	require.Eventually(t, func() bool { return ok(w.records()) }, 60*time.Second, 10*time.Millisecond, what)
}

func count(rs []rec, kind string) (n int) {
	for _, r := range rs {
		if r.Kind == kind {
			n++
		}
	}
	return n
}

func message(conv, ts, thread string) map[string]any {
	m := map[string]any{"type": "message", "channel": conv, "ts": ts, "user": "U0PEER", "text": "live " + ts}
	if thread != "" {
		m["thread_ts"] = thread
	}
	return m
}

// setup starts a synced daemon over a fake workspace with general (C1,
// holding parent), random (C2), and a live socket.
func setup(t *testing.T, b *bus.Bus) (e *env, srv *fakeslack.Server, sock *fakeslack.Socket, parent string, stop func()) {
	t.Helper()
	ws := fakeslack.NewWorkspace("T0WATCH", "U0SELF")
	ws.Plan = "std"
	ws.AddUser("U0SELF")
	ws.AddUser("U0PEER")
	created := time.Now().Add(-48 * time.Hour).Unix()
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: created})
	ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "random", Kind: "channel", Member: true, Created: created})
	parent = fmt.Sprintf("%d.000100", time.Now().Add(-time.Hour).Unix())
	ws.Post("C1", fakeslack.SimMessage{TS: parent, User: "U0PEER", Text: "parent"})
	srv = fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	sock = srv.ServeSocket()

	e = newEnv(t)
	stop = startDaemon(t, e, srv.URL, b)
	e.put("sim", "T0WATCH", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))
	require.Eventually(t, func() bool {
		r := e.run("sync", "status")
		var st wire.SyncStatus
		if r.code != 0 || json.Unmarshal([]byte(r.stdout), &st) != nil || len(st.Logins) != 1 {
			return false
		}
		l := st.Logins[0]
		return l.State == wire.SyncIdle && l.Feed.State == wire.FeedLive && l.Feed.Reconciling == 0
	}, 30*time.Second, 20*time.Millisecond, "general reconciled with the feed live")
	return e, srv, sock, parent, stop
}

// historyCount pages messages history of conv to the end.
func historyCount(t *testing.T, e *env, conv string) int {
	t.Helper()
	n, cursor := 0, ""
	for {
		args := []string{"messages", "history", conv, "--limit", "1000"}
		if cursor != "" {
			args = append(args, "--cursor", cursor)
		}
		r := e.run(args...)
		require.Equal(t, 0, r.code, r.stderr)
		var page wire.MessageList
		require.NoError(t, json.Unmarshal([]byte(r.stdout), &page))
		n += len(page.Items)
		if page.NextCursor == "" {
			return n
		}
		cursor = page.NextCursor
	}
}

func TestWatchersShareTheFeedAndASlowOneOverflows(t *testing.T) {
	b := bus.New()
	e, _, sock, parent, _ := setup(t, b)

	fast := watch(t, e, url.Values{"conversation": {"general"}, "kinds": {"messages"}}, nil)
	sub := fast.records()[0]
	assert.True(t, sub.FeedLive)
	assert.Equal(t, []wire.WatchConversation{{ID: "C1", Name: "general"}}, sub.Filter.Conversations)
	assert.Equal(t, []string{"messages"}, sub.Filter.Kinds)
	gate := make(chan struct{})
	slow := watch(t, e, url.Values{}, gate)
	assert.Equal(t, bus.Groups(), slow.records()[0].Filter.Kinds)
	thread := watch(t, e, url.Values{"thread": {"#general:" + parent}}, nil)
	users := watch(t, e, url.Values{"kinds": {"users"}}, nil)
	assert.Equal(t, 4, b.Len())

	const n = 3000
	base := time.Now().Unix()
	ts := func(i int) string { return fmt.Sprintf("%d.%06d", base, 1000+i) }
	for i := range n {
		require.NoError(t, sock.Push(t.Context(), message("C1", ts(i), "")))
	}
	require.NoError(t, sock.Push(t.Context(), message("C2", ts(n), "")))
	require.NoError(t, sock.Push(t.Context(), message("C1", ts(n+1), parent)))
	require.NoError(t, sock.Push(t.Context(), map[string]any{"type": "user_change", "user": map[string]any{
		"id": "U0PEER", "name": "peer", "real_name": "Peer Renamed", "profile": map[string]any{"display_name": "peer"},
	}}))

	thread.until(t, "thread reply", func(rs []rec) bool { return count(rs, wire.WatchEvent) == 1 })
	r := thread.records()[1]
	var m wire.Message
	require.NoError(t, json.Unmarshal(r.Message, &m), "a message event carries the stored message, rendered like messages get")
	assert.Equal(t, "live "+ts(n+1), m.Text)
	assert.Equal(t, "U0PEER", m.Author.ID)
	assert.NotEmpty(t, m.Author.Name, "names resolve at render time")
	assert.Equal(t, parent, m.ThreadTS)
	assert.Nil(t, r.Payload, "Slack's event never leaves the daemon")
	r.Message = nil
	assert.Equal(t, rec{Kind: "event", Type: "message", Group: "replies", Conversation: "C1", ThreadTS: parent, TS: ts(n + 1)}, r)

	fast.until(t, "every general message", func(rs []rec) bool { return count(rs, wire.WatchEvent) >= n })
	events := fast.records()[1:]
	require.Len(t, events, n, "no gap, no other conversation, no reply")
	for i, r := range events {
		require.Equal(t, ts(i), r.TS, "in order")
		require.Equal(t, "messages", r.Group)
	}

	close(gate)
	total := func(rs []rec) (sum int) {
		for _, r := range rs {
			if r.Kind == wire.WatchEvent {
				sum++
			}
			sum += r.Dropped
		}
		return sum
	}
	slow.until(t, "slow reader: delivered + dropped = published", func(rs []rec) bool { return total(rs) == n+3 })
	gaps := 0
	for _, r := range slow.records() {
		if r.Kind == wire.WatchGap {
			gaps++
			assert.Equal(t, wire.GapOverflow, r.Reason)
			assert.Positive(t, r.Dropped)
		}
	}
	assert.Equal(t, 1, gaps, "one run of drops is one gap")
	users.until(t, "user change", func(rs []rec) bool { return count(rs, wire.WatchEvent) == 1 })
	assert.Equal(t, rec{Kind: "event", Type: "user_change", Group: "users", Member: "U0PEER"}, users.records()[1], "a users event names the member")
	assert.Equal(t, n+1, historyCount(t, e, "C1"), "the store kept every event the slow reader lost, plus the parent")

	sock.Drop()
	for _, w := range []*watcher{fast, slow, thread, users} {
		w.until(t, "feed_disconnected gap", func(rs []rec) bool {
			last := rs[len(rs)-1]
			return last.Kind == wire.WatchGap && last.Reason == wire.GapFeedDisconnected
		})
	}

	fast.cancel()
	require.Eventually(t, func() bool { return b.Len() == 3 }, 5*time.Second, 10*time.Millisecond, "a canceled watcher unsubscribes")
	require.ErrorIs(t, <-fast.done, context.Canceled)

	// The CLI ends with the closing record and the failure it names.
	cliDone := make(chan result, 1)
	go func() { cliDone <- e.runCtx(context.Background(), "watch", "--conversation", "random") }()
	require.Eventually(t, func() bool { return b.Len() == 4 }, 5*time.Second, 10*time.Millisecond)
	reconnect, cancelWait := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancelWait()
	require.NoError(t, sock.WaitConnected(reconnect, 2), "the feed reconnects after the drop")
	require.NoError(t, sock.Push(t.Context(), message("C2", ts(n+2), "")))
	slow.until(t, "random message", func(rs []rec) bool { return rs[len(rs)-1].TS == ts(n+2) })
	require.Equal(t, 0, e.run("sync", "disable").code)
	res := <-cliDone
	assert.Equal(t, 6, res.code, res.stderr)
	assert.Equal(t, "conflict", res.failure(t)["class"])
	lines := strings.Split(strings.TrimSpace(res.stdout), "\n")
	require.GreaterOrEqual(t, len(lines), 3, "subscribed, the event, closed")
	assert.Contains(t, lines[0], `"kind":"subscribed"`)
	assert.Contains(t, lines[1], `"kind":"event"`)
	assert.Contains(t, lines[1], `"message":{`, "the CLI forwards an event whose message is a record")
	assert.Contains(t, lines[len(lines)-1], `"kind":"closed","reason":"sync_disabled"`)
	for _, w := range []*watcher{slow, thread, users} {
		require.NoError(t, <-w.done, "stream ended by the daemon")
		last := w.records()[len(w.records())-1]
		assert.Equal(t, rec{Kind: wire.WatchClosed, Reason: wire.ClosedSyncDisabled}, rec{Kind: last.Kind, Reason: last.Reason})
	}
	assert.Zero(t, b.Len())

	r2 := e.run("watch")
	assert.Equal(t, "conflict", r2.failure(t)["class"], "sync off: refused up front")
	assert.Empty(t, r2.stdout)
}

func TestWatchEndsWhenTheLoginExpires(t *testing.T) {
	b := bus.New()
	e, srv, sock, _, _ := setup(t, b)
	cliDone := make(chan result, 1)
	go func() { cliDone <- e.runCtx(context.Background(), "watch", "--kinds", "reactions") }()
	w := watch(t, e, url.Values{}, nil)
	require.Eventually(t, func() bool { return b.Len() == 2 }, 5*time.Second, 10*time.Millisecond)
	srv.Inject("client.getWebSocketURL", fakeslack.SlackError("invalid_auth"))
	sock.Drop()
	require.NoError(t, <-w.done)
	rs := w.records()
	assert.Equal(t, wire.WatchLoginExpired, rs[len(rs)-1].Kind)
	res := <-cliDone
	assert.Equal(t, 3, res.code, res.stderr)
	assert.Contains(t, res.failure(t)["next_step"], "auth login")
	assert.Contains(t, res.stdout, `"kind":"login_expired"`)
}

func TestDaemonShutdownClosesStreams(t *testing.T) {
	b := bus.New()
	e, _, _, _, stop := setup(t, b)
	cliDone := make(chan result, 1)
	go func() { cliDone <- e.runCtx(context.Background(), "watch") }()
	w := watch(t, e, url.Values{"kinds": {"users"}}, nil)
	require.Eventually(t, func() bool { return b.Len() == 2 }, 5*time.Second, 10*time.Millisecond)

	// An interrupted CLI exits canceled and its subscription goes away.
	ctx, cancel := context.WithCancel(context.Background())
	canceled := make(chan result, 1)
	go func() { canceled <- e.runCtx(ctx, "watch") }()
	require.Eventually(t, func() bool { return b.Len() == 3 }, 5*time.Second, 10*time.Millisecond)
	cancel()
	res := <-canceled
	assert.Equal(t, 130, res.code, res.stderr)
	require.Eventually(t, func() bool { return b.Len() == 2 }, 5*time.Second, 10*time.Millisecond)

	stop()
	require.NoError(t, <-w.done)
	rs := w.records()
	assert.Equal(t, rec{Kind: wire.WatchClosed, Reason: wire.ClosedDaemonStopped}, rec{Kind: rs[len(rs)-1].Kind, Reason: rs[len(rs)-1].Reason})
	res = <-cliDone
	assert.Equal(t, 8, res.code, res.stderr)
	sc := bufio.NewScanner(strings.NewReader(res.stdout))
	var last string
	for sc.Scan() {
		last = sc.Text()
	}
	assert.Contains(t, last, `"reason":"daemon_stopped"`)
}

func TestUnknownConversationIsNotFound(t *testing.T) {
	e, _, _, _, _ := setup(t, bus.New())
	r := e.run("watch", "--conversation", "#nope")
	assert.Equal(t, 5, r.code)
	assert.Empty(t, r.stdout)
	assert.Contains(t, r.failure(t)["next_step"], "conversations list")
}

// put stores a login with the given session.
func (e *env) put(name, team, user, xoxc, xoxd string) {
	e.t.Helper()
	v, err := authreg.NewConsentVerifier(rand.Reader, "code-"+name)
	require.NoError(e.t, err)
	_, err = e.manager.Put(e.t.Context(), authreg.NewLogin{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: user,
		XOXC: xoxc, XOXD: xoxd, Consent: v,
	})
	require.NoError(e.t, err)
}
