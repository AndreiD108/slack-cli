package mutate

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// postAt answers chat.postMessage with ts, calling during first, without
// storing anything: the test seeds the message the check reads back.
func (f *fixture) postAt(ts string, during func()) {
	f.srv.Handle("chat.postMessage", func(fakeslack.Request) (int, []byte) {
		if during != nil {
			during()
		}
		return http.StatusOK, []byte(`{"ok":true,"channel":"C1","ts":"` + ts + `"}`)
	})
}

func TestReservationCommitsBeforeSlackIsContacted(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", self, "hello", "", false)
	var seen attempts.AttemptState
	f.postAt(ts, func() { seen = f.attempt("attempt-reserve").State })

	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-reserve", Conversation: "C1", Text: "hello"})
	require.NoError(t, err)
	assert.Equal(t, attempts.AttemptReserved, seen, "the reservation is readable while Slack handles the write")
	a := f.attempt("attempt-reserve")
	assert.Equal(t, attempts.AttemptConfirmed, a.State)
	assert.Equal(t, wire.OpMessageSend, a.Operation)
	assert.JSONEq(t, `{"conversation":"C1"}`, string(a.Target))
	assert.JSONEq(t, `{"ok":true,"channel":"C1","ts":"`+ts+`"}`, string(a.Slack))
}

func TestConcurrentDuplicateSendsOnce(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", self, "once", "", false)
	arrived, release := make(chan struct{}), make(chan struct{})
	f.postAt(ts, func() {
		close(arrived)
		<-release
	})
	req := wire.MessageSendRequest{AttemptID: "attempt-dup", Conversation: "C1", Text: "once"}

	var wg sync.WaitGroup
	var firstErr error
	wg.Go(func() { _, firstErr = f.m.Send(t.Context(), f.login, req) })
	<-arrived
	_, err := f.m.Send(t.Context(), f.login, req)
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, "uncertain", fe.Details[wire.DetailAttemptState])
	assert.Contains(t, fe.NextStep, "messages history C1")
	close(release)
	wg.Wait()

	require.NoError(t, firstErr)
	assert.Len(t, f.srv.RequestsFor("chat.postMessage"), 1)
}

func TestReplayReturnsTheStoredOutcomeWithoutSlack(t *testing.T) {
	f := newFixture(t)
	req := wire.MessageSendRequest{AttemptID: "attempt-replay", Conversation: "#general", Text: "hi"}
	first := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	again := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	assert.Equal(t, first, again)
	assert.Len(t, f.srv.RequestsFor("chat.postMessage"), 1)

	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-replay", Conversation: "C1", Text: "other"})
	require.NoError(t, err, "the target is the conversation, not the text")
	_, err = f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-replay", Conversation: "P1", Text: "hi"})
	fe := failed(t, err)
	assert.Equal(t, failure.Usage, fe.Class)
	assert.Contains(t, fe.NextStep, "attempts get attempt-replay")

	_, err = f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-refused", Conversation: "C2", Text: "hi"})
	stored := failed(t, err)
	_, err = f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-refused", Conversation: "C2", Text: "hi"})
	replayed := failed(t, err)
	assert.Equal(t, stored.Class, replayed.Class)
	assert.Equal(t, stored.Message, replayed.Message)
	assert.Equal(t, "failed", replayed.Details[wire.DetailAttemptState])
	assert.Len(t, f.srv.RequestsFor("chat.postMessage"), 2)
}

func TestAttemptIDIsChecked(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "short", Conversation: "C1", Text: "hi"})
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())
}

func TestStaleSessionSendsNothing(t *testing.T) {
	f := newFixture(t)
	require.NoError(t, f.st.Bind(t.Context(), store.Binding{TeamID: team, Host: host, Login: "a", UserID: self, Generation: 2}))
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-stale", Conversation: "C1", Text: "hi"})
	fe := failed(t, err)
	assert.Equal(t, failure.Conflict, fe.Class)
	assert.Contains(t, fe.Message, "nothing was sent")
	assert.Empty(t, f.srv.RequestsFor("chat.postMessage"))
}

func TestLostReplyIsUncertain(t *testing.T) {
	f := newFixture(t)
	f.srv.Inject("chat.postMessage", fakeslack.Status(http.StatusBadGateway))
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-lost", Conversation: "C1", Text: "hi"})
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, "uncertain", fe.Details[wire.DetailAttemptState])
	assert.Contains(t, fe.NextStep, "do not resend blindly")
	assert.Equal(t, attempts.AttemptUncertain, f.attempt("attempt-lost").State)
	assert.Len(t, f.srv.RequestsFor("chat.postMessage"), 1, "a mutation is never retried")
}

func TestSlackRefusalFailsTheAttempt(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-refused", Conversation: "C2", Text: "hi"})
	fe := failed(t, err)
	assert.Equal(t, failure.NotFound, fe.Class)
	assert.Equal(t, "not_in_channel", fe.Details["slack_error"])
	assert.Equal(t, "failed", fe.Details[wire.DetailAttemptState])
	a := f.attempt("attempt-refused")
	assert.Equal(t, attempts.AttemptFailed, a.State)
	assert.JSONEq(t, `{"ok":false,"error":"not_in_channel"}`, string(a.Slack))
}

func TestCheckContradictionIsConflictAfterOneRecheck(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", peer, "someone else", "", false)
	f.postAt(ts, nil)
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-mismatch", Conversation: "C1", Text: "mine"})
	fe := failed(t, err)
	assert.Equal(t, failure.Conflict, fe.Class)
	assert.Equal(t, "failed", fe.Details[wire.DetailAttemptState])
	assert.Equal(t, map[string]any{"ts": ts, "user": peer}, fe.Details["observed"])
	assert.Equal(t, 1, f.waits)
	assert.Len(t, f.srv.RequestsFor("conversations.history"), 2)
	assert.Equal(t, attempts.AttemptFailed, f.attempt("attempt-mismatch").State)
}

func TestCheckThatCannotReadIsUncertain(t *testing.T) {
	f := newFixture(t)
	f.srv.Inject("conversations.history", fakeslack.SlackError("internal_error"))
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-unread", Conversation: "C1", Text: "hi"})
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, "uncertain", fe.Details[wire.DetailAttemptState])
	assert.Contains(t, fe.Message, "reading it back failed")
	assert.Zero(t, f.waits, "only a contradiction is rechecked")
	a := f.attempt("attempt-unread")
	assert.Equal(t, attempts.AttemptUncertain, a.State)
	assert.NotEmpty(t, a.Slack, "Slack's reply was recorded before the check")
}

func TestCanceledRequestStillRecordsTheOutcome(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", self, "late", "", false)
	ctx, cancel := context.WithCancel(t.Context())
	f.postAt(ts, cancel)
	_, err := f.m.Send(ctx, f.login, wire.MessageSendRequest{AttemptID: "attempt-cancel", Conversation: "C1", Text: "late"})
	require.NoError(t, err)
	assert.Equal(t, attempts.AttemptConfirmed, f.attempt("attempt-cancel").State)
}

func TestRecordedOutcomeIsTheReply(t *testing.T) {
	f := newFixture(t)
	reply := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-out", Conversation: "C1", Text: "hi"}))
	var stored wire.MessageWritten
	require.NoError(t, json.Unmarshal(f.attempt("attempt-out").Outcome, &stored))
	assert.Equal(t, reply, stored)
	assert.WithinDuration(t, time.Now(), f.attempt("attempt-out").UpdatedAt, time.Minute)
}

func TestReloginAfterConsentSendsNothing(t *testing.T) {
	f := newFixture(t)
	f.gen.Store(2)
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-relogin", Conversation: "C1", Text: "hi"})
	fe := failed(t, err)
	assert.Equal(t, failure.Conflict, fe.Class)
	assert.Contains(t, fe.Message, "was not sent")
	assert.Empty(t, f.srv.RequestsFor("chat.postMessage"), "the new session's credentials are never used")
	assert.Equal(t, attempts.AttemptFailed, f.attempt("attempt-relogin").State)
}

func TestSpentBudgetIsStillRecorded(t *testing.T) {
	f := newFixture(t)
	f.m.Budget = 50 * time.Millisecond
	f.srv.Handle("chat.postMessage", func(fakeslack.Request) (int, []byte) {
		time.Sleep(300 * time.Millisecond)
		return http.StatusOK, []byte(`{"ok":true,"channel":"C1","ts":"1700000000.000001"}`)
	})
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-budget", Conversation: "C1", Text: "hi"})
	assert.Equal(t, "uncertain", failed(t, err).Details[wire.DetailAttemptState])
	assert.Equal(t, attempts.AttemptUncertain, f.attempt("attempt-budget").State, "recorded after the budget ran out")
}

func TestLocalApplyFailureRecoversOnReplay(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", self, "hi", "", false)
	f.postAt(ts, func() {
		// A re-login rebinds the archive while Slack handles the write.
		require.NoError(t, f.st.Bind(t.Context(), store.Binding{TeamID: team, Host: host, Login: "a", UserID: self, Generation: 2}))
	})
	req := wire.MessageSendRequest{AttemptID: "attempt-local", Conversation: "C1", Text: "hi"}
	reply, err := f.m.Send(t.Context(), f.login, req)
	require.NoError(t, err)
	var got map[string]any
	raw, _ := json.Marshal(reply)
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Equal(t, true, got[wire.FieldLocalPending])
	_, stored := f.message("C1", ts)
	assert.False(t, stored)
	assert.Equal(t, attempts.AttemptConfirmed, f.attempt("attempt-local").State)

	relogged := f.login
	relogged.Scope.Generation = 2
	again, err := f.m.Send(t.Context(), relogged, req)
	require.NoError(t, err)
	var replayed map[string]any
	require.NoError(t, json.Unmarshal(again.(json.RawMessage), &replayed))
	assert.NotContains(t, replayed, wire.FieldLocalPending, "the replay applied the stored events")
	_, stored = f.message("C1", ts)
	assert.True(t, stored)
	assert.Len(t, f.srv.RequestsFor("chat.postMessage"), 1, "recovery never resends")
	a := f.attempt("attempt-local")
	assert.Nil(t, a.Local)
	assert.JSONEq(t, string(again.(json.RawMessage)), string(a.Outcome))
}

func TestReplayFromAnotherWorkspaceIsRefused(t *testing.T) {
	f := newFixture(t)
	req := wire.MessageSendRequest{AttemptID: "attempt-team", Conversation: "C1", Text: "hi"}
	_, err := f.m.Send(t.Context(), f.login, req)
	require.NoError(t, err)
	require.NoError(t, f.st.Bind(t.Context(), store.Binding{TeamID: "T0OTHER", Host: "other.slack.com", Login: "a", UserID: self, Generation: 1}))
	require.NoError(t, f.st.WriteTeam(t.Context(), store.Scope{TeamID: "T0OTHER", Generation: 1}, func(tx *store.TeamTx) error {
		return tx.UpsertConversation(store.Conversation{ID: "C1", Kind: store.KindChannel, Name: "general", Joined: true})
	}))
	other := f.login
	other.Scope, other.Reads.TeamID = store.Scope{TeamID: "T0OTHER", Generation: 1}, "T0OTHER"
	_, err = f.m.Send(t.Context(), other, req)
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Len(t, f.srv.RequestsFor("chat.postMessage"), 1)
}

func TestFailedMembershipApplyIsNotReplayed(t *testing.T) {
	f := newFixture(t)
	f.srv.Handle("conversations.join", func(fakeslack.Request) (int, []byte) {
		require.NoError(t, f.st.Bind(t.Context(), store.Binding{TeamID: team, Host: host, Login: "a", UserID: self, Generation: 2}))
		f.ws.SetMember("C2", true)
		return http.StatusOK, []byte(`{"ok":true,"channel":{"id":"C2","is_channel":true,"is_member":true}}`)
	})
	req := wire.ConversationTarget{AttemptID: "attempt-join", Conversation: "C2"}
	reply, err := f.m.SetMember(t.Context(), f.login, req, true)
	require.NoError(t, err)
	raw, _ := json.Marshal(reply)
	assert.Contains(t, string(raw), wire.FieldLocalPending)
	assert.Nil(t, f.attempt("attempt-join").Local, "a join has no ordering fence, so it is not kept for replay")

	relogged := f.login
	relogged.Scope.Generation = 2
	again, err := f.m.SetMember(t.Context(), relogged, req, true)
	require.NoError(t, err)
	assert.JSONEq(t, string(raw), string(again.(json.RawMessage)))
	assert.False(t, f.conversation("C2").Joined, "nothing replayed over later membership changes")
}
