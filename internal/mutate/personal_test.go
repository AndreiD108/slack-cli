package mutate

import (
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"
	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/personal"
)

func (f *fixture) saved() []userstate.SavedItem {
	f.t.Helper()
	rows, err := userstate.SavedItems(f.st, f.t.Context(), team, userstate.SavedFilter{})
	require.NoError(f.t, err)
	return rows
}

func (f *fixture) marker(conv, thread string) string {
	f.t.Helper()
	m, _, err := userstate.GetReadMarker(f.st, f.t.Context(), team, conv, thread)
	require.NoError(f.t, err)
	return m.LastRead
}

func TestSavedAddCompleteRemove(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", peer, "keep this", "", true)
	due := time.Now().Add(time.Hour).Unix()

	added := decode[wire.SavedWritten](t)(f.m.SavedAdd(t.Context(), f.login,
		wire.SavedAddRequest{AttemptID: "attempt-save-1", Conversation: "#general", TS: ts, DueUnix: due}))
	assert.Equal(t, wire.SavedItem{
		Type: "message", Conversation: "C1", TS: ts, State: wire.SavedOpen, Permalink: added.Item.Permalink,
		CreatedAt: added.Item.CreatedAt, DueAt: time.Unix(due, 0).UTC().Format(time.RFC3339),
	}, added.Item)
	rows := f.saved()
	require.Len(t, rows, 1)
	assert.Equal(t, due, rows[0].DateDue)

	done := decode[wire.SavedWritten](t)(f.m.SavedComplete(t.Context(), f.login,
		wire.SavedTarget{AttemptID: "attempt-save-2", Conversation: "C1", TS: ts}))
	assert.Equal(t, wire.SavedCompleted, done.Item.State)
	assert.NotEmpty(t, done.Item.DoneAt)
	assert.Equal(t, "completed", f.saved()[0].State)

	removed := decode[wire.SavedRemoved](t)(f.m.SavedRemove(t.Context(), f.login,
		wire.SavedTarget{AttemptID: "attempt-save-3", Conversation: "C1", TS: ts}))
	assert.Equal(t, wire.SavedRemoved{AttemptID: "attempt-save-3", Type: "message", Conversation: "C1", TS: ts}, removed)
	assert.Empty(t, f.saved())
	assert.Len(t, f.srv.RequestsFor("saved.delete"), 1)
	assert.Equal(t, attempts.AttemptConfirmed, f.attempt("attempt-save-3").State)
}

func TestSavedRemoveMissingSendsNothing(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", peer, "never saved", "", true)
	_, err := f.m.SavedRemove(t.Context(), f.login, wire.SavedTarget{AttemptID: "attempt-miss-1", Conversation: "C1", TS: ts})
	fe := failed(t, err)
	assert.Equal(t, failure.NotFound, fe.Class)
	assert.Contains(t, fe.NextStep, "saved list")
	assert.Equal(t, string(attempts.AttemptFailed), fe.Details[wire.DetailAttemptState])
	assert.Empty(t, f.srv.RequestsFor("saved.delete"))
}

func TestSavedRefusesBadTarget(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.SavedAdd(t.Context(), f.login, wire.SavedAddRequest{AttemptID: "attempt-bad-1", Conversation: "C1", TS: "17"})
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	_, err = f.m.SavedAdd(t.Context(), f.login, wire.SavedAddRequest{AttemptID: "attempt-bad-2", Conversation: "#nope", TS: "1700000000.000001"})
	assert.Equal(t, failure.NotFound, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())
}

func TestReminderTextAddCompleteDelete(t *testing.T) {
	f := newFixture(t)
	at := time.Now().Add(2 * time.Hour).Unix()

	added := decode[wire.SavedWritten](t)(f.m.ReminderAdd(t.Context(), f.login,
		wire.ReminderAddRequest{AttemptID: "attempt-rem-1", Text: " water the plants ", AtUnix: at}))
	assert.Equal(t, "reminder", added.Item.Type)
	assert.Equal(t, "water the plants", added.Item.Text)
	assert.Equal(t, time.Unix(at, 0).UTC().Format(time.RFC3339), added.Item.DueAt)
	require.NotEmpty(t, added.Item.ID)
	require.Len(t, f.saved(), 1)

	done := decode[wire.SavedWritten](t)(f.m.ReminderComplete(t.Context(), f.login,
		wire.ReminderTarget{AttemptID: "attempt-rem-2", ID: added.Item.ID}))
	assert.Equal(t, wire.SavedCompleted, done.Item.State)
	late := f.saved()[0].Raw

	gone := decode[wire.SavedRemoved](t)(f.m.ReminderDelete(t.Context(), f.login,
		wire.ReminderTarget{AttemptID: "attempt-rem-3", ID: added.Item.ID}))
	assert.Equal(t, wire.SavedRemoved{AttemptID: "attempt-rem-3", Type: "reminder", ID: added.Item.ID}, gone)
	assert.Empty(t, f.saved())

	raw, err := slackEvent(map[string]any{"type": personal.KindSavedUpdated, "saved": late})
	require.NoError(t, err)
	_, err = f.m.Applier.Apply(t.Context(), apply.Target{Scope: f.login.Scope, UserID: self}, apply.Event{Kind: personal.KindSavedUpdated, Raw: raw})
	require.NoError(t, err)
	assert.Empty(t, f.saved(), "the completion's live event, arriving after the delete, does not restore the item")
}

func TestReminderOnMessageSavesWithDue(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", peer, "remind me", "", true)
	at := time.Now().Add(time.Hour).Unix()
	added := decode[wire.SavedWritten](t)(f.m.ReminderAdd(t.Context(), f.login,
		wire.ReminderAddRequest{AttemptID: "attempt-remm-1", Conversation: "C1", TS: ts, AtUnix: at}))
	assert.Equal(t, "message", added.Item.Type)
	assert.Equal(t, time.Unix(at, 0).UTC().Format(time.RFC3339), added.Item.DueAt)
	assert.Equal(t, wire.OpReminderAdd, f.attempt("attempt-remm-1").Operation)
	assert.Empty(t, f.srv.RequestsFor("reminders.add"))
}

func TestReminderUsage(t *testing.T) {
	f := newFixture(t)
	for _, req := range []wire.ReminderAddRequest{
		{AttemptID: "attempt-ru-1", Text: "no time"},
		{AttemptID: "attempt-ru-2", AtUnix: 1},
		{AttemptID: "attempt-ru-3", Text: "both", AtUnix: 1, Conversation: "C1", TS: "1700000000.000001"},
	} {
		_, err := f.m.ReminderAdd(t.Context(), f.login, req)
		assert.Equal(t, failure.Usage, failed(t, err).Class, req.AttemptID)
	}
	_, err := f.m.ReminderComplete(t.Context(), f.login, wire.ReminderTarget{AttemptID: "attempt-ru-4"})
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())
}

func TestUnsupportedMethodNamesIt(t *testing.T) {
	f := newFixture(t)
	f.srv.Reply("reminders.add", []byte(`{"ok":false,"error":"unknown_method"}`))
	_, err := f.m.ReminderAdd(t.Context(), f.login, wire.ReminderAddRequest{AttemptID: "attempt-uns-1", Text: "x", AtUnix: 1})
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, true, fe.Details["unsupported"])
	assert.Equal(t, "reminders.add", fe.Details["slack_method"])
	assert.Equal(t, string(attempts.AttemptFailed), fe.Details[wire.DetailAttemptState])
}

func TestMarkConversationReadThenUnread(t *testing.T) {
	f := newFixture(t)
	first := f.seed("C1", peer, "one", "", true)
	second := f.seed("C1", peer, "two", "", true)

	read := decode[wire.ReadMarked](t)(f.m.Mark(t.Context(), f.login,
		wire.ReadMarkRequest{AttemptID: "attempt-mark-1", Conversation: "#general"}, true))
	assert.Equal(t, wire.ReadMarked{AttemptID: "attempt-mark-1", Conversation: "C1", LastRead: second}, read)
	assert.Equal(t, second, f.marker("C1", ""))

	unread := decode[wire.ReadMarked](t)(f.m.Mark(t.Context(), f.login,
		wire.ReadMarkRequest{AttemptID: "attempt-mark-2", Conversation: "C1", TS: first}, false))
	assert.Equal(t, beforeTS(first), unread.LastRead)
	assert.Equal(t, beforeTS(first), f.marker("C1", ""))
	assert.Equal(t, beforeTS(first), f.srv.RequestsFor("conversations.mark")[1].Form.Get("ts"))
}

func TestMarkThreadReadThenUnread(t *testing.T) {
	f := newFixture(t)
	parent := f.seed("C1", peer, "parent", "", true)
	reply := f.seed("C1", self, "reply", parent, true)

	read := decode[wire.ReadMarked](t)(f.m.Mark(t.Context(), f.login,
		wire.ReadMarkRequest{AttemptID: "attempt-tmark-1", Conversation: "C1", ThreadTS: parent}, true))
	assert.Equal(t, reply, read.LastRead)
	assert.Equal(t, reply, f.marker("C1", parent))

	unread := decode[wire.ReadMarked](t)(f.m.Mark(t.Context(), f.login,
		wire.ReadMarkRequest{AttemptID: "attempt-tmark-2", Conversation: "C1", ThreadTS: parent, TS: reply}, false))
	assert.Equal(t, beforeTS(reply), unread.LastRead)
	assert.Equal(t, beforeTS(reply), f.marker("C1", parent))
	assert.Equal(t, "0", f.srv.RequestsFor("subscriptions.thread.mark")[1].Form.Get("read"))
}

func TestMarkRefusals(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.Mark(t.Context(), f.login, wire.ReadMarkRequest{AttemptID: "attempt-mr-1", Conversation: "C1"}, false)
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	_, err = f.m.Mark(t.Context(), f.login, wire.ReadMarkRequest{AttemptID: "attempt-mr-2", Conversation: "P1"}, true)
	assert.Equal(t, failure.NotFound, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())
}

func TestMarkReplayKeepsDefaultTarget(t *testing.T) {
	f := newFixture(t)
	f.seed("C1", peer, "one", "", true)
	req := wire.ReadMarkRequest{AttemptID: "attempt-mrp-1", Conversation: "C1"}
	first := decode[wire.ReadMarked](t)(f.m.Mark(t.Context(), f.login, req, true))
	f.seed("C1", peer, "two", "", true)
	again := decode[wire.ReadMarked](t)(f.m.Mark(t.Context(), f.login, req, true))
	assert.Equal(t, first, again)
	assert.Len(t, f.srv.RequestsFor("conversations.mark"), 1)
}

func TestBeforeTS(t *testing.T) {
	assert.Equal(t, "1699999999.999999", beforeTS("1700000000.000000"))
	assert.Equal(t, "1700000000.000041", beforeTS("1700000000.000042"))
	assert.Equal(t, "bad", beforeTS("bad"))
}
