//go:build integration

package content_test

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/internal/store/attempts"
)

// leaveOpenAttempt stores a reserved attempt as a daemon that died mid-write
// would leave it.
func leaveOpenAttempt(t *testing.T, e *env, team, user, id string) {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: e.paths.DataDir})
	require.NoError(t, err)
	defer func() { require.NoError(t, st.Close()) }()
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "sim.slack.com", Login: "sim", UserID: user, Generation: 1}))
	require.NoError(t, st.WriteTeam(t.Context(), store.Scope{TeamID: team, Generation: 1}, func(tx *store.TeamTx) error {
		_, _, err := attempts.ReserveAttempt(tx, attempts.Attempt{ID: id, Login: "sim", Operation: wire.OpMessageSend, Target: json.RawMessage(`{"conversation":"C1"}`)})
		return err
	}))
}

func TestMutationsThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0MUT", "U0SELF")
	ws.AddUser("U0PEER")
	now := time.Now()
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "lobby", Kind: "channel", Created: now.Add(-time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U0PEER"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	sock := srv.ServeSocket()

	e := newEnv(t)
	leaveOpenAttempt(t, e, "T0MUT", "U0SELF", "attempt-left-open")
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0MUT", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))
	require.Eventually(t, func() bool {
		return e.run("conversations", "get", "C2").code == 0 && e.run("members", "get", "U0PEER").code == 0
	}, 30*time.Second, 20*time.Millisecond, "conversations and members listed")

	var attempt wire.AttemptReply
	e.run("attempts", "get", "attempt-left-open").decode(t, &attempt)
	assert.Equal(t, "uncertain", attempt.Attempt.State, "an attempt open at start is uncertain")

	send := []string{"messages", "send", "#general", "--text", "hello & welcome"}
	for _, code := range []string{"", "wrong"} {
		args := send
		if code != "" {
			args = append(append([]string{}, send...), "--consent-code", code)
		}
		r := e.run(args...)
		assert.Equal(t, "consent", r.failure(t)["class"], code)
		assert.Equal(t, 4, r.code)
	}
	assert.Empty(t, srv.RequestsFor("chat.postMessage"), "a refused consent code sends nothing")

	consented := func(args ...string) []string { return append(args, "--consent-code", "code-sim") }
	var sent wire.MessageWritten
	e.run(consented(append(send, "--attempt-id", "attempt-send-1")...)...).decode(t, &sent)
	assert.Equal(t, "C1", sent.Conversation)
	post := srv.RequestsFor("chat.postMessage")
	require.Len(t, post, 1)
	assert.Equal(t, "C1", post[0].Form.Get("channel"))
	assert.Equal(t, "hello & welcome", post[0].Form.Get("text"))

	var msg wire.MessageReply
	e.run("messages", "get", "C1", sent.TS).decode(t, &msg)
	assert.Equal(t, "hello &amp; welcome", msg.Message.Text, "readable at once, before any websocket event")

	var again wire.MessageWritten
	e.run(consented(append(send, "--attempt-id", "attempt-send-1")...)...).decode(t, &again)
	assert.Equal(t, sent, again)
	assert.Len(t, srv.RequestsFor("chat.postMessage"), 1, "a known attempt id replays without Slack")
	e.run("attempts", "get", "attempt-send-1").decode(t, &attempt)
	assert.Equal(t, "confirmed", attempt.Attempt.State)

	var reply wire.MessageWritten
	e.run(consented("messages", "reply", "C1", sent.TS, "--text", "in thread", "--broadcast")...).decode(t, &reply)
	assert.Equal(t, sent.TS, reply.ThreadTS)
	assert.Equal(t, "true", srv.RequestsFor("chat.postMessage")[1].Form.Get("reply_broadcast"))

	var edited wire.MessageWritten
	e.run(consented("messages", "edit", "C1", sent.TS, "--text", "edited")...).decode(t, &edited)
	assert.NotEmpty(t, edited.EditedTS)
	e.run("messages", "get", "C1", sent.TS).decode(t, &msg)
	assert.Equal(t, "edited", msg.Message.Text)

	var reaction wire.ReactionWritten
	e.run(consented("reactions", "add", "C1", sent.TS, "thumbsup")...).decode(t, &reaction)
	assert.Equal(t, "+1", reaction.Name)
	assert.Equal(t, "thumbsup", srv.RequestsFor("reactions.add")[0].Form.Get("name"))
	e.run(consented("reactions", "remove", "C1", sent.TS, "thumbsup")...).decode(t, &reaction)
	assert.False(t, reaction.Unchanged)
	assert.Equal(t, "+1", reaction.Name)

	var deleted wire.MessageDeleted
	e.run(consented("messages", "delete", "C1", reply.TS)...).decode(t, &deleted)
	e.run("messages", "get", "C1", reply.TS).decode(t, &msg)
	assert.True(t, msg.Message.Deleted)

	var opened wire.ConversationOpened
	e.run(consented("conversations", "open", "--member", "U0PEER")...).decode(t, &opened)
	assert.Equal(t, "D1", opened.Conversation)
	assert.Equal(t, "U0PEER", srv.RequestsFor("conversations.open")[0].Form.Get("users"))

	var membership wire.MembershipChanged
	e.run(consented("conversations", "join", "#lobby")...).decode(t, &membership)
	assert.True(t, membership.Member)
	var conv wire.ConversationReply
	e.run("conversations", "get", "C2").decode(t, &conv)
	assert.True(t, conv.Conversation.Joined)
	e.run(consented("conversations", "leave", "C2")...).decode(t, &membership)
	assert.False(t, membership.Member)
	e.run("conversations", "get", "C2").decode(t, &conv)
	assert.False(t, conv.Conversation.Joined)

	r := e.run(consented("messages", "edit", "C1", "1700000000.000001", "--text", "x")...)
	f := r.failure(t)
	assert.Equal(t, "not_found", f["class"])
	details, _ := f["details"].(map[string]any)
	assert.Equal(t, "message_not_found", details["slack_error"])
	assert.Equal(t, "failed", details[wire.DetailAttemptState])
	assert.NotEmpty(t, details[wire.DetailAttemptID])
}
