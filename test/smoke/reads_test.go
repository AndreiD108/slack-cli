//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testReadCommands posts a thread to the general channel and reads it back
// with the read commands once the feed stored it: conversations, members,
// history, the message, and the thread, without freshness once current.
func testReadCommands(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)

	general := waitGeneralCurrent(t, l)

	var conversations wire.ConversationList
	decodeDoc(t, l, &conversations, "conversations", "list", "--kind", "channel", "--joined", "--limit", "200")
	ids := make([]string, len(conversations.Items))
	for i, c := range conversations.Items {
		ids[i] = c.ID
	}
	assert.Contains(t, ids, general)
	assert.Empty(t, conversations.Freshness, "the directory was listed since sync started")

	var conv wire.ConversationReply
	decodeDoc(t, l, &conv, "conversations", "get", general)
	assert.True(t, conv.Conversation.Joined)
	var matches wire.ConversationMatches
	decodeDoc(t, l, &matches, "conversations", "resolve", "#"+conv.Conversation.Name)
	assert.Contains(t, matchIDs(matches), general)

	post := func(params map[string]string) string {
		t.Helper()
		raw, err := l.SlackCall(t.Context(), "chat.postMessage", params)
		require.NoError(t, err)
		var msg struct {
			TS string `json:"ts"`
		}
		require.NoError(t, json.Unmarshal(raw, &msg))
		require.NotEmpty(t, msg.TS)
		l.Cleanup("delete read probe "+msg.TS, func(ctx context.Context) error {
			_, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": general, "ts": msg.TS})
			return err
		})
		return msg.TS
	}
	parent := post(map[string]string{"channel": general, "text": "smoke reads " + l.RunID.Name("parent")})
	reply := post(map[string]string{"channel": general, "thread_ts": parent, "text": "smoke reads " + l.RunID.Name("reply")})

	var thread wire.MessageList
	require.Eventually(t, func() bool {
		decodeDoc(t, l, &thread, "threads", "replies", general, parent)
		return len(thread.Items) == 2
	}, time.Minute, time.Second, "the posted thread never reached the archive")
	assert.Equal(t, []string{parent, reply}, []string{thread.Items[0].TS, thread.Items[1].TS}, "parent first")
	assert.Empty(t, thread.Freshness, "a stored thread of a current conversation")

	var history wire.MessageList
	decodeDoc(t, l, &history, "messages", "history", general, "--since", parent, "--limit", "5")
	i := slices.IndexFunc(history.Items, func(m wire.Message) bool { return m.TS == parent })
	require.GreaterOrEqual(t, i, 0, "the parent is in history")
	assert.Equal(t, 1, history.Items[i].ReplyCount)
	assert.False(t, slices.ContainsFunc(history.Items, func(m wire.Message) bool { return m.TS == reply }), "replies stay in the thread")
	assert.NotContains(t, l.Doc("messages", "history", general, "--since", parent, "--limit", "5"), "freshness",
		"a current archive reply carries no freshness")

	isReply := func(m wire.Message) bool { return m.TS == reply }
	decodeDoc(t, l, &history, "messages", "history", general, "--since", reply, "--replies")
	assert.True(t, slices.ContainsFunc(history.Items, isReply), "--replies: the reply is in a window that starts after its parent")
	decodeDoc(t, l, &history, "messages", "history", general, "--since", reply)
	assert.False(t, slices.ContainsFunc(history.Items, isReply), "plain history leaves the reply out")
	needle := strings.ToUpper(l.RunID.Name("reply"))
	decodeDoc(t, l, &history, "messages", "history", general, "--replies", "--contains", needle, "--limit", "5")
	require.Len(t, history.Items, 1, "--contains: only the reply, any case")
	assert.Equal(t, reply, history.Items[0].TS)
	decodeDoc(t, l, &history, "messages", "list", "--contains", needle, "--limit", "5")
	require.Len(t, history.Items, 1)
	assert.Equal(t, reply, history.Items[0].TS)

	var around wire.AroundReply
	decodeDoc(t, l, &around, "messages", "around", general, reply)
	assert.Equal(t, wire.ContainerThread, around.Container)
	assert.Equal(t, parent, around.ThreadTS)
	require.Len(t, around.Items, 2)
	assert.Equal(t, parent, around.Items[0].TS, "the parent is the first item")
	assert.True(t, around.Items[1].Anchor)

	var got wire.MessageReply
	decodeDoc(t, l, &got, "messages", "get", general, reply)
	assert.Equal(t, "smoke reads "+l.RunID.Name("reply"), got.Message.Text)
	assert.Contains(t, got.Message.Permalink, "thread_ts="+parent)

	var linked wire.MessageReply
	decodeDoc(t, l, &linked, "messages", "get", got.Message.Permalink)
	assert.Equal(t, got.Message, linked.Message)
	assert.Equal(t, got.Freshness, linked.Freshness)
	var linkedAround wire.AroundReply
	decodeDoc(t, l, &around, "messages", "around", general, reply)
	decodeDoc(t, l, &linkedAround, "messages", "around", got.Message.Permalink)
	assert.Equal(t, around, linkedAround)
	var linkedThread wire.MessageList
	decodeDoc(t, l, &thread, "threads", "replies", general, parent)
	decodeDoc(t, l, &linkedThread, "threads", "replies", got.Message.Permalink)
	assert.Equal(t, thread, linkedThread)
	decodeDoc(t, l, &linked, "messages", "get", thread.Items[0].Permalink)
	assert.Equal(t, parent, linked.Message.TS)
	channelURL := strings.Split(got.Message.Permalink, "/p")[0]
	var linkedHistory wire.MessageList
	decodeDoc(t, l, &history, "messages", "history", general, "--since", reply)
	decodeDoc(t, l, &linkedHistory, "messages", "history", channelURL, "--since", reply)
	assert.Equal(t, history, linkedHistory)

	testReadEnumeration(t, l, general, parent, reply, got.Message.Author.ID)
	author := got.Message.Author.ID
	require.NotEmpty(t, author)
	var member wire.MemberReply
	require.Eventually(t, func() bool {
		res := l.Run("members", "get", author)
		if res.Exit == exitNotFound {
			return false
		}
		require.Zero(t, res.Exit, l.Redact(string(res.Stderr)))
		require.NoError(t, json.Unmarshal(res.Stdout, &member))
		return member.Member.Handle != ""
	}, 5*time.Minute, time.Second, "the message author never reached the member directory")
	var members wire.MemberMatches
	decodeDoc(t, l, &members, "members", "resolve", member.Member.Handle)
	assert.True(t, slices.ContainsFunc(members.Matches, func(m wire.MemberMatch) bool { return m.ID == author }))
	var list wire.MemberList
	decodeDoc(t, l, &list, "members", "list", "--name-contains", member.Member.Handle)
	assert.True(t, slices.ContainsFunc(list.Items, func(m wire.Member) bool { return m.ID == author }))
}

// decodeDoc runs a finite command and decodes its document into out.
func decodeDoc(t *testing.T, l *harness.Lane, out any, args ...string) {
	t.Helper()
	raw, err := json.Marshal(l.Doc(args...))
	require.NoError(t, err)
	reflect.ValueOf(out).Elem().SetZero()
	require.NoError(t, json.Unmarshal(raw, out))
}

func matchIDs(m wire.ConversationMatches) []string {
	out := make([]string, len(m.Matches))
	for i, x := range m.Matches {
		out[i] = x.ID
	}
	return out
}
