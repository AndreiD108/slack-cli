package mutate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestOpenDMSelfDMAndGroupDM(t *testing.T) {
	f := newFixture(t)
	dm := decode[wire.ConversationOpened](t)(f.m.Open(t.Context(), f.login, wire.ConversationOpenRequest{AttemptID: "attempt-open1", Members: []string{"name-U0PEER"}}))
	assert.Equal(t, wire.ConversationOpened{AttemptID: "attempt-open1", Conversation: "D1", ConversationKind: "dm", Members: []string{peer}}, dm)
	assert.Equal(t, peer, f.srv.RequestsFor("conversations.open")[0].Form.Get("users"))

	own := decode[wire.ConversationOpened](t)(f.m.Open(t.Context(), f.login, wire.ConversationOpenRequest{AttemptID: "attempt-open2", Members: []string{self}}))
	assert.Equal(t, "dm", own.ConversationKind)
	assert.Equal(t, []string{self}, own.Members)
	c := f.conversation(own.Conversation)
	assert.Equal(t, store.KindDM, c.Kind, "the new self-DM is stored by im_open")

	group := decode[wire.ConversationOpened](t)(f.m.Open(t.Context(), f.login, wire.ConversationOpenRequest{
		AttemptID: "attempt-open3", Members: []string{"U0THIRD", peer, self, peer},
	}))
	assert.Equal(t, "group_dm", group.ConversationKind)
	assert.Equal(t, []string{peer, "U0THIRD"}, group.Members, "deduplicated, sorted, without the login")
	assert.Equal(t, peer+",U0THIRD", f.srv.RequestsFor("conversations.open")[2].Form.Get("users"))
	assert.Equal(t, store.KindGroupDM, f.conversation(group.Conversation).Kind)
	assert.Equal(t, []string{"im_open", "im_open", "mpim_open"}, f.eventKinds())
}

func TestOpenRefusesUnknownMembers(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.Open(t.Context(), f.login, wire.ConversationOpenRequest{AttemptID: "attempt-open1", Members: []string{"nobody"}})
	assert.Equal(t, failure.NotFound, failed(t, err).Class)
	_, err = f.m.Open(t.Context(), f.login, wire.ConversationOpenRequest{AttemptID: "attempt-open2"})
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())
}

func TestJoinAndLeave(t *testing.T) {
	f := newFixture(t)
	joined := decode[wire.MembershipChanged](t)(f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-join1", Conversation: "#lobby"}, true))
	assert.Equal(t, wire.MembershipChanged{AttemptID: "attempt-join1", Conversation: "C2", Member: true}, joined)
	assert.True(t, f.conversation("C2").Joined, "SetMembership ran through apply")

	again := decode[wire.MembershipChanged](t)(f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-join2", Conversation: "C2"}, true))
	assert.True(t, again.Unchanged)

	left := decode[wire.MembershipChanged](t)(f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-leave1", Conversation: "C2"}, false))
	assert.False(t, left.Member)
	assert.False(t, f.conversation("C2").Joined)
	notMember := decode[wire.MembershipChanged](t)(f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-leave2", Conversation: "C2"}, false))
	assert.True(t, notMember.Unchanged)

	private := decode[wire.MembershipChanged](t)(f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-leave3", Conversation: "P1"}, false))
	assert.False(t, private.Member, "a private channel is invisible once left; channel_not_found confirms it")
	assert.False(t, f.conversation("P1").Joined)
	kinds := f.eventKinds()
	assert.Equal(t, "group_left", kinds[len(kinds)-1])

	_, err := f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-join3", Conversation: "D1"}, true)
	fe := failed(t, err)
	assert.Equal(t, failure.Usage, fe.Class)
	assert.Contains(t, fe.NextStep, "conversations open")
}

func TestJoinThatSlackDoesNotReflectIsConflict(t *testing.T) {
	f := newFixture(t)
	f.srv.Handle("conversations.join", func(fakeslack.Request) (int, []byte) {
		return 200, []byte(`{"ok":true,"channel":{"id":"C2","is_channel":true,"is_member":true}}`)
	})
	_, err := f.m.SetMember(t.Context(), f.login, wire.ConversationTarget{AttemptID: "attempt-join1", Conversation: "C2"}, true)
	fe := failed(t, err)
	require.Equal(t, failure.Conflict, fe.Class)
	assert.Equal(t, map[string]any{"id": "C2", "is_member": false}, fe.Details["observed"])
	assert.False(t, f.conversation("C2").Joined, "nothing applied locally")
}
