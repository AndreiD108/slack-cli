//go:build integration

package content_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-reads"
	fakeXOXD = "xoxd-Reads/Cookie=="
)

// startDaemon runs the real daemon on e's paths with Slack clients pointed at
// slackURL; the CLI and the daemon share the system machine identity.
func startDaemon(t *testing.T, e *env, slackURL string) {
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
			Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			NewClient: func(o slackapi.Options) *slackapi.Client {
				o.BaseURL, o.Interval = slackURL, time.Millisecond
				return slackapi.New(o)
			},
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	require.Eventually(t, func() bool { _, err := os.Stat(e.paths.Socket); return err == nil }, 5*time.Second, 10*time.Millisecond)
}

// decode requires success and decodes the stdout document into out, zeroed
// first so an omitted field never keeps an earlier value.
func (r result) decode(t *testing.T, out any) {
	t.Helper()
	reflect.ValueOf(out).Elem().SetZero()
	require.Equal(t, 0, r.code, r.stderr)
	require.NoError(t, json.Unmarshal([]byte(r.stdout), out), r.stdout)
}

func ids[T any](items []T, id func(T) string) []string {
	out := make([]string, len(items))
	for i, x := range items {
		out[i] = id(x)
	}
	return out
}

func TestReadsThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0READ", "U0SELF")
	ws.Plan = "std"
	now := time.Now()
	ws.AddUser("U0SELF")
	ws.AddUser("U0PEER")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "elsewhere", Kind: "channel", Created: now.Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U0PEER"})
	ws.AddConversation(fakeslack.SimConversation{ID: "M1", Name: "mpdm-renamed--gone-1", Kind: "mpim", Members: []string{"U0SELF", "U0PEER"}})
	base := now.Add(-time.Hour).Unix()
	at := func(i int) string { return fmt.Sprintf("%d.%06d", base, 100+i) }
	for i := range 5 {
		ws.Post("C1", fakeslack.SimMessage{TS: at(i), User: "U0PEER", Text: fmt.Sprintf("hello <@U0SELF> %d", i)})
	}
	ws.Reply("C1", at(4), fakeslack.SimMessage{TS: at(10), User: "U0SELF", Text: "first reply"})
	ws.Reply("C1", at(4), fakeslack.SimMessage{TS: at(11), User: "U0PEER", Text: "second reply"})
	ws.Post("D1", fakeslack.SimMessage{TS: at(20), User: "U0PEER", Text: "older parent"})
	ws.Post("D1", fakeslack.SimMessage{TS: at(21), User: "U0SELF", Text: "in the window"})
	ws.Reply("D1", at(20), fakeslack.SimMessage{TS: at(22), User: "U0SELF", Text: "late reply"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServePersonal(ws)
	sock := srv.ServeSocket()

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0READ", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))

	var conv wire.ConversationReply
	var last string
	ok := assert.Eventually(t, func() bool {
		r := e.run("conversations", "get", "C1")
		if r.code != 0 {
			return false
		}
		r.decode(t, &conv)
		last = r.stdout
		return !strings.Contains(r.stdout, `"freshness"`)
	}, 30*time.Second, 20*time.Millisecond, "C1 hydrated, directory listed, read markers refreshed: no freshness")
	require.True(t, ok, "last reply: %s", last)
	assert.True(t, conv.Conversation.Joined)

	var list wire.ConversationList
	e.run("conversations", "list").decode(t, &list)
	byID := map[string]wire.Conversation{}
	for _, c := range list.Items {
		byID[c.ID] = c
	}
	require.Contains(t, byID, "C2")
	assert.False(t, byID["C2"].Joined)
	require.Contains(t, byID, "D1")
	assert.Equal(t, "name-U0PEER", byID["D1"].Members[0].Name)
	require.Eventually(t, func() bool {
		var g wire.ConversationReply
		e.run("conversations", "get", "M1").decode(t, &g)
		return len(g.Conversation.Members) == 2 && g.Conversation.Members[0].ID == "U0PEER"
	}, 10*time.Second, 20*time.Millisecond, "group DM members read from Slack, not from the stale name")
	e.run("conversations", "list", "--unjoined").decode(t, &list)
	assert.Equal(t, []string{"C2"}, ids(list.Items, func(c wire.Conversation) string { return c.ID }))

	var cm wire.ConversationMatches
	e.run("conversations", "resolve", "#general").decode(t, &cm)
	require.Len(t, cm.Matches, 1)
	assert.Equal(t, "C1", cm.Matches[0].ID)
	e.run("conversations", "resolve", "@name-U0PEER").decode(t, &cm)
	require.Len(t, cm.Matches, 1)
	assert.Equal(t, "D1", cm.Matches[0].ID)

	var members wire.MemberList
	e.run("members", "list", "--name-contains", "peer").decode(t, &members)
	assert.Equal(t, []string{"U0PEER"}, ids(members.Items, func(m wire.Member) string { return m.ID }))
	var member wire.MemberReply
	e.run("members", "get", "U0PEER").decode(t, &member)
	assert.Equal(t, "name-U0PEER", member.Member.Handle)
	var mm wire.MemberMatches
	e.run("members", "resolve", "name-U0SELF").decode(t, &mm)
	require.Len(t, mm.Matches, 1)
	assert.Equal(t, "U0SELF", mm.Matches[0].ID)

	var history wire.MessageList
	e.run("messages", "history", "C1", "--limit", "2").decode(t, &history)
	assert.Equal(t, []string{at(4), at(3)}, ids(history.Items, func(m wire.Message) string { return m.TS }))
	assert.Equal(t, 2, history.Items[0].ReplyCount)
	assert.Equal(t, []wire.Mention{{Type: wire.MentionUser, ID: "U0SELF", Name: "name-U0SELF"}}, history.Items[0].Mentions)
	require.NotEmpty(t, history.NextCursor)
	historyCursor := history.NextCursor
	var older wire.MessageList
	e.run("messages", "history", "C1", "--limit", "10", "--cursor", historyCursor).decode(t, &older)
	assert.Equal(t, []string{at(2), at(1), at(0)}, ids(older.Items, func(m wire.Message) string { return m.TS }))
	assert.Empty(t, older.NextCursor)
	var bounded wire.MessageList
	e.run("messages", "history", "C1", "--since", fmt.Sprintf("%d.0001", base), "--until", fmt.Sprintf("%d.000101", base)).decode(t, &bounded)
	assert.Equal(t, []string{at(1), at(0)}, ids(bounded.Items, func(m wire.Message) string { return m.TS }),
		"short-fraction bounds are inclusive of the stored six-digit ts")

	var msg wire.MessageReply
	e.run("messages", "get", "C1", at(10)).decode(t, &msg)
	assert.Equal(t, "first reply", msg.Message.Text)
	assert.Equal(t, at(4), msg.Message.ThreadTS)

	var thread wire.MessageList
	e.run("threads", "replies", "C1", at(4)).decode(t, &thread)
	assert.Equal(t, []string{at(4), at(10), at(11)}, ids(thread.Items, func(m wire.Message) string { return m.TS }))
	assert.Nil(t, thread.Freshness, "a stored thread has nothing to add")

	var week wire.MessageList
	require.Eventually(t, func() bool {
		e.run("messages", "history", "D1", "--since", at(21), "--until", at(22), "--replies").decode(t, &week)
		return len(week.Items) == 2
	}, 10*time.Second, 20*time.Millisecond, "D1 hydrated with its thread")
	assert.Equal(t, []string{at(22), at(21)}, ids(week.Items, func(m wire.Message) string { return m.TS }),
		"the reply under the older parent is in the window by its own ts")
	assert.Equal(t, at(20), week.Items[0].ThreadTS)
	e.run("messages", "history", "D1", "--since", at(21), "--until", at(22)).decode(t, &week)
	assert.Equal(t, []string{at(21)}, ids(week.Items, func(m wire.Message) string { return m.TS }), "plain history: top level only")

	var around wire.AroundReply
	e.run("messages", "around", "C1", at(2), "--before", "1").decode(t, &around)
	assert.Equal(t, wire.ContainerTopLevel, around.Container)
	assert.Equal(t, []string{at(1), at(2), at(3), at(4)}, ids(around.Items, func(m wire.Message) string { return m.TS }),
		"replies 10 and 11 stay in their thread")
	assert.True(t, around.Items[1].Anchor)
	assert.Equal(t, 1, around.Before)
	assert.Equal(t, 2, around.After, "fewer than asked: the stored edge")
	e.run("messages", "around", "D1", at(22)).decode(t, &around)
	assert.Equal(t, wire.ContainerThread, around.Container)
	assert.Equal(t, []string{at(20), at(22)}, ids(around.Items, func(m wire.Message) string { return m.TS }), "parent first")
	assert.Nil(t, around.Freshness)

	for _, tc := range []struct {
		args  []string
		class string
		step  string
	}{
		{[]string{"messages", "around", "C1", at(30)}, "not_found", "messages history C1"},
		{[]string{"messages", "history", "C1", "--replies", "--cursor", historyCursor}, "usage", "messages history --replies"},
		{[]string{"threads", "replies", "C1", at(4), "--cursor", historyCursor}, "usage", "threads replies"},
		{[]string{"messages", "get", "C1", at(30)}, "not_found", "messages history C1"},
		{[]string{"conversations", "get", "C9"}, "not_found", "conversations resolve C9"},
		{[]string{"members", "resolve", "nobody"}, "not_found", "members list"},
		{[]string{"messages", "history", "C1", "--login", "nope"}, "not_found", "auth list"},
	} {
		r := e.run(tc.args...)
		require.NotEqual(t, 0, r.code, "%v: %s", tc.args, r.stdout)
		f := r.failure(t)
		assert.Equal(t, tc.class, f["class"], tc.args)
		assert.Contains(t, f["next_step"], tc.step, tc.args)
	}
	testEnumeration(t, e, at)
	testURLReads(t, e, srv, at)
}

// An expired login still reads its archive, with one login block saying so,
// while a mutation keeps failing with class auth.
func TestReadOnExpiredLoginCarriesLoginBlock(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0DEAD", "U0DEAD")
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("dead", "T0DEAD", "U0DEAD", "xoxc-revoked", fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	var list wire.ConversationList
	require.Eventually(t, func() bool {
		r := e.run("conversations", "list", "--login", "dead")
		require.Equal(t, 0, r.code, r.stderr)
		list = wire.ConversationList{}
		r.decode(t, &list)
		return len(list.Freshness) == 1 && list.Freshness[0].Reason == wire.ReasonLoginExpired
	}, 10*time.Second, 20*time.Millisecond, "the login expires and reads report it")
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeLogin, State: wire.FreshStale, Reason: wire.ReasonLoginExpired}, list.Freshness[0])

	r := e.run("messages", "send", "C1", "--text", "hello", "--login", "dead", "--consent-code", "code-dead")
	require.NotEqual(t, 0, r.code, r.stdout)
	f := r.failure(t)
	assert.Equal(t, "auth", f["class"])
	assert.Contains(t, f["next_step"], "slack-cli auth login dead.slack.com")
}
