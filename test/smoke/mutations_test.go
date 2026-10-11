//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testMutations runs every write command in a run-id channel: send, reply,
// edit, react with an alias, unreact, delete; leave and rejoin; then opens
// the self-DM and sends to it. Each write is read back at once from the
// local archive, before any websocket event.
func testMutations(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedLive(t, l, login)
	var self string
	require.NoError(t, openArchive(t, l).QueryRowContext(t.Context(),
		`SELECT user_id FROM login_bindings WHERE team_id = ?`, harness.TeamID).Scan(&self))

	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("writes")})
	require.NoError(t, err)
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(created, &channel))
	id := channel.Channel.ID
	require.NotEmpty(t, id)
	l.Cleanup("archive channel "+id, func(ctx context.Context) error { return l.ArchiveChannel(ctx, id) })
	require.Eventually(t, func() bool { return l.Run("conversations", "get", id).Exit == 0 },
		time.Minute, time.Second, "the created channel never reached the archive from the feed")

	var sent wire.MessageWritten
	mutateDoc(t, l, &sent, "messages", "send", id, "--text", "smoke writes <parent> & more")
	require.NotEmpty(t, sent.TS)
	var msg wire.MessageReply
	decodeDoc(t, l, &msg, "messages", "get", id, sent.TS)
	assert.Equal(t, "smoke writes &lt;parent&gt; &amp; more", msg.Message.Text, "stored as Slack escaped it")

	var reply wire.MessageWritten
	mutateDoc(t, l, &reply, "messages", "reply", id, sent.TS, "--text", "smoke writes reply")
	assert.Equal(t, sent.TS, reply.ThreadTS)

	var edited wire.MessageWritten
	mutateDoc(t, l, &edited, "messages", "edit", id, sent.TS, "--text", "smoke writes edited")
	assert.NotEmpty(t, edited.EditedTS)
	decodeDoc(t, l, &msg, "messages", "get", id, sent.TS)
	assert.Equal(t, "smoke writes edited", msg.Message.Text)

	var reaction wire.ReactionWritten
	mutateDoc(t, l, &reaction, "reactions", "add", id, sent.TS, "thumbsup")
	assert.Equal(t, "+1", reaction.Name, "Slack stores the thumbsup alias as +1")
	assert.False(t, reaction.Unchanged)
	mutateDoc(t, l, &reaction, "reactions", "add", id, sent.TS, "+1")
	assert.True(t, reaction.Unchanged)
	mutateDoc(t, l, &reaction, "reactions", "remove", id, sent.TS, "thumbsup")
	assert.False(t, reaction.Unchanged, "Slack maps the alias on remove too")
	assert.Equal(t, "+1", reaction.Name)
	mutateDoc(t, l, &reaction, "reactions", "remove", id, sent.TS, "+1")
	assert.True(t, reaction.Unchanged)

	var deleted wire.MessageDeleted
	mutateDoc(t, l, &deleted, "messages", "delete", id, reply.TS)
	decodeDoc(t, l, &msg, "messages", "get", id, reply.TS)
	assert.True(t, msg.Message.Deleted)
	mutateDoc(t, l, &deleted, "messages", "delete", id, sent.TS)
	assertJournalKinds(t, l, id, sent.TS, []string{"message_created", "message_edited", "reaction_added", "reaction_removed", "message_deleted"})
	assertJournalKinds(t, l, id, reply.TS, []string{"message_created", "message_deleted"})

	var attempt wire.AttemptReply
	decodeDoc(t, l, &attempt, "attempts", "get", sent.AttemptID)
	assert.Equal(t, "confirmed", attempt.Attempt.State)
	assert.Equal(t, wire.OpMessageSend, attempt.Attempt.Operation)

	var membership wire.MembershipChanged
	mutateDoc(t, l, &membership, "conversations", "leave", id)
	assert.False(t, membership.Member)
	var conv wire.ConversationReply
	decodeDoc(t, l, &conv, "conversations", "get", id)
	assert.False(t, conv.Conversation.Joined)
	mutateDoc(t, l, &membership, "conversations", "join", id)
	assert.True(t, membership.Member)
	assert.False(t, membership.Unchanged)
	decodeDoc(t, l, &conv, "conversations", "get", id)
	assert.True(t, conv.Conversation.Joined)

	var opened wire.ConversationOpened
	mutateDoc(t, l, &opened, "conversations", "open", "--member", self)
	assert.Equal(t, "dm", opened.ConversationKind)
	require.NotEmpty(t, opened.Conversation)
	var note wire.MessageWritten
	mutateDoc(t, l, &note, "messages", "send", opened.Conversation, "--text", "smoke writes "+l.RunID.Name("self-dm"))
	l.Cleanup("delete self-DM note "+note.TS, func(ctx context.Context) error {
		_, err := l.ExecMutation(ctx, "messages", "delete", opened.Conversation, note.TS)
		return err
	})
	decodeDoc(t, l, &msg, "messages", "get", opened.Conversation, note.TS)
	assert.Equal(t, self, msg.Message.Author.ID)
}

// mutateDoc runs a write command with the run's consent code and decodes its
// document into out, zeroed first: omitted false fields must not keep an
// earlier value.
func mutateDoc(t *testing.T, l *harness.Lane, out any, args ...string) {
	t.Helper()
	reflect.ValueOf(out).Elem().SetZero()
	raw, err := json.Marshal(l.Mutate(args...))
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(raw, out))
}
