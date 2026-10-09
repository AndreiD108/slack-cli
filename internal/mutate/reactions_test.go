package mutate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestReactionAliasAddAndRemove(t *testing.T) {
	f := newFixture(t)
	ts := f.seed("C1", peer, "ship it?", "", true)
	req := func(id string) wire.ReactionRequest {
		return wire.ReactionRequest{AttemptID: id, Conversation: "C1", TS: ts, Name: ":thumbsup:"}
	}

	added := decode[wire.ReactionWritten](t)(f.m.React(t.Context(), f.login, req("attempt-add1"), true))
	assert.Equal(t, "+1", added.Name, "Slack stores the alias under its canonical name")
	assert.False(t, added.Unchanged)
	assert.Equal(t, "thumbsup", f.srv.RequestsFor("reactions.add")[0].Form.Get("name"))
	assert.Equal(t, []string{"reaction_added"}, f.eventKinds())

	again := decode[wire.ReactionWritten](t)(f.m.React(t.Context(), f.login, req("attempt-add2"), true))
	assert.True(t, again.Unchanged)
	assert.Equal(t, "thumbsup", again.Name, "nothing changed, so the stored name is unknown")
	assert.Equal(t, []string{"reaction_added"}, f.eventKinds(), "an unchanged reaction applies nothing")

	removed := decode[wire.ReactionWritten](t)(f.m.React(t.Context(), f.login, req("attempt-rm1"), false))
	assert.Equal(t, "+1", removed.Name)
	assert.False(t, removed.Unchanged)
	assert.Equal(t, []string{"reaction_added", "reaction_removed"}, f.eventKinds())

	plus := req("attempt-rm2")
	plus.Name = "+1"
	gone := decode[wire.ReactionWritten](t)(f.m.React(t.Context(), f.login, plus, false))
	assert.True(t, gone.Unchanged)
}

func TestReactionNameAndTargetAreChecked(t *testing.T) {
	f := newFixture(t)
	_, err := f.m.React(t.Context(), f.login, wire.ReactionRequest{AttemptID: "attempt-name", Conversation: "C1", TS: "1700000000.000001", Name: "two words"}, true)
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Empty(t, f.srv.Requests())

	_, err = f.m.React(t.Context(), f.login, wire.ReactionRequest{AttemptID: "attempt-gone", Conversation: "C1", TS: "1700000000.000009", Name: "eyes"}, true)
	fe := failed(t, err)
	assert.Equal(t, failure.NotFound, fe.Class, "the read before the write fails the attempt as not sent")
	assert.Equal(t, "failed", fe.Details[wire.DetailAttemptState])
	assert.Empty(t, f.srv.RequestsFor("reactions.add"))
}

func TestReacted(t *testing.T) {
	for _, c := range []struct {
		name          string
		before, after []string
		add, same     bool
		want          string
		ok            bool
	}{
		{"eyes", nil, []string{"eyes"}, true, false, "eyes", true},
		{"thumbsup", nil, []string{"+1"}, true, false, "+1", true},
		{"thumbsup", []string{"+1"}, []string{"+1"}, true, true, "thumbsup", true},
		{"eyes", nil, nil, true, false, "eyes", false},
		{"eyes", nil, []string{"eyes", "fire"}, true, false, "eyes", true},
		{"thumbsup", nil, []string{"+1", "fire"}, true, false, "thumbsup", false},
		{"eyes", []string{"eyes"}, nil, false, false, "eyes", true},
		{"thumbsup", []string{"+1"}, nil, false, false, "+1", true},
		{"eyes", []string{"eyes"}, []string{"eyes"}, false, false, "eyes", false},
		{"eyes", nil, nil, false, true, "eyes", true},
	} {
		got, ok := reacted(c.name, c.before, c.after, c.add, c.same)
		require.Equal(t, c.ok, ok, "%+v", c)
		assert.Equal(t, c.want, got, "%+v", c)
	}
}
