package mutate

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestSendStoresTheMessageLocally(t *testing.T) {
	f := newFixture(t)
	blocks := json.RawMessage(`[{"type":"section","text":{"type":"mrkdwn","text":"a"}}]`)
	reply := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{
		AttemptID: "attempt-send", Conversation: "#general", Text: "fish & chips <soon>", Blocks: blocks,
	}))
	assert.Equal(t, "C1", reply.Conversation)
	assert.Equal(t, "attempt-send", reply.AttemptID)

	reqs := f.srv.RequestsFor("chat.postMessage")
	require.Len(t, reqs, 1)
	assert.Equal(t, "C1", reqs[0].Form.Get("channel"))
	assert.Equal(t, "fish & chips <soon>", reqs[0].Form.Get("text"))
	assert.JSONEq(t, string(blocks), reqs[0].Form.Get("blocks"))
	assert.False(t, reqs[0].Form.Has("thread_ts"))

	m, ok := f.message("C1", reply.TS)
	require.True(t, ok, "applied before any websocket event")
	assert.Equal(t, "fish &amp; chips &lt;soon&gt;", m.Text, "stored as Slack holds it")
	assert.Equal(t, self, m.User)
	assert.Contains(t, f.eventKinds(), "message")
}

func TestReplyAndBroadcast(t *testing.T) {
	f := newFixture(t)
	parent := f.seed("C1", peer, "question", "", true)
	reply := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{
		AttemptID: "attempt-reply", Conversation: "C1", ThreadTS: parent, Broadcast: true, Text: "answer",
	}))
	assert.Equal(t, parent, reply.ThreadTS)
	assert.True(t, reply.Broadcast)
	req := f.srv.RequestsFor("chat.postMessage")[0]
	assert.Equal(t, parent, req.Form.Get("thread_ts"))
	assert.Equal(t, "true", req.Form.Get("reply_broadcast"))
	assert.Equal(t, wire.OpMessageReply, f.attempt("attempt-reply").Operation)
	m, ok := f.message("C1", reply.TS)
	require.True(t, ok)
	assert.Equal(t, parent, m.ThreadTS)

	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-bcast", Conversation: "C1", Broadcast: true, Text: "x"})
	assert.Equal(t, failure.Usage, failed(t, err).Class, "--broadcast without a thread")
}

func TestContentAndTimestampAreChecked(t *testing.T) {
	f := newFixture(t)
	for _, err := range []error{
		second(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-empty", Conversation: "C1", Text: "  "})),
		second(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-badts", Conversation: "C1", ThreadTS: "12", Text: "x"})),
		second(f.m.Edit(t.Context(), f.login, wire.MessageEditRequest{AttemptID: "attempt-badts", Conversation: "C1", TS: "x", Text: "x"})),
		second(f.m.Delete(t.Context(), f.login, wire.MessageTarget{AttemptID: "attempt-badts", Conversation: "C1", TS: "1.2"})),
	} {
		assert.Equal(t, failure.Usage, failed(t, err).Class)
	}
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-nowhere", Conversation: "#nowhere", Text: "x"})
	assert.Equal(t, failure.NotFound, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())
}

func TestEditStoredAndUnstoredMessages(t *testing.T) {
	f := newFixture(t)
	top := f.seed("C1", self, "draft", "", true)
	reply := decode[wire.MessageWritten](t)(f.m.Edit(t.Context(), f.login, wire.MessageEditRequest{AttemptID: "attempt-edit1", Conversation: "C1", TS: top, Text: "final"}))
	assert.Equal(t, top, reply.TS)
	assert.NotEmpty(t, reply.EditedTS)
	assert.Empty(t, reply.ThreadTS)
	m, _ := f.message("C1", top)
	assert.Equal(t, "final", m.Text)
	assert.Equal(t, reply.EditedTS, m.EditedTS)
	assert.Contains(t, f.eventKinds(), "message_changed")

	parent := f.seed("C1", peer, "parent", "", false)
	unstored := f.seed("C1", self, "typo", parent, false)
	reply = decode[wire.MessageWritten](t)(f.m.Edit(t.Context(), f.login, wire.MessageEditRequest{AttemptID: "attempt-edit2", Conversation: "C1", TS: unstored, Text: "fixed"}))
	assert.Equal(t, parent, reply.ThreadTS, "found as a thread reply after missing in history")

	_, err := f.m.Edit(t.Context(), f.login, wire.MessageEditRequest{AttemptID: "attempt-edit3", Conversation: "C1", TS: parent, Text: "mine now"})
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, "cant_update_message", fe.Details["slack_error"])
}

func TestDeleteConfirmsAbsence(t *testing.T) {
	f := newFixture(t)
	top := f.seed("C1", self, "oops", "", true)
	got := decode[wire.MessageDeleted](t)(f.m.Delete(t.Context(), f.login, wire.MessageTarget{AttemptID: "attempt-del1", Conversation: "C1", TS: top}))
	assert.Equal(t, wire.MessageDeleted{AttemptID: "attempt-del1", Conversation: "C1", TS: top}, got)
	m, _ := f.message("C1", top)
	assert.True(t, m.Deleted)
	assert.Contains(t, f.eventKinds(), "message_deleted")

	parent := f.seed("C1", peer, "parent", "", false)
	unstored := f.seed("C1", self, "reply", parent, false)
	_, err := f.m.Delete(t.Context(), f.login, wire.MessageTarget{AttemptID: "attempt-del2", Conversation: "C1", TS: unstored})
	require.NoError(t, err)

	_, err = f.m.Delete(t.Context(), f.login, wire.MessageTarget{AttemptID: "attempt-del3", Conversation: "C1", TS: top})
	fe := failed(t, err)
	assert.Equal(t, failure.NotFound, fe.Class)
	assert.Equal(t, "message_not_found", fe.Details["slack_error"])
}

func TestNormalTextUndoesSlackEscaping(t *testing.T) {
	for in, want := range map[string]string{
		"a &amp; b &lt;c&gt;":                     "a & b <c>",
		"see <https://x.test/a?b=1|x.test/a>":     "see https://x.test/a?b=1",
		"mail <mailto:a@x.test|a@x.test> ":        "mail mailto:a@x.test",
		"<https://x.test> and <https://y.test|y>": "https://x.test and https://y.test",
	} {
		assert.Equal(t, normalText(want), normalText(in), in)
	}
}

func second(_ any, err error) error { return err }
