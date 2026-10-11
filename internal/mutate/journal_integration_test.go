//go:build integration

package mutate

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestConfirmedMutationsRecordJournalOnce(t *testing.T) {
	f := newFixture(t)
	b, err := f.st.Journal(t.Context(), team, self)
	require.NoError(t, err)
	req := wire.MessageSendRequest{AttemptID: "journal-send", Conversation: "C1", Text: "first"}
	sent := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	_, err = f.m.Send(t.Context(), f.login, req)
	require.NoError(t, err)
	_, err = f.m.Edit(t.Context(), f.login, wire.MessageEditRequest{AttemptID: "journal-edit", Conversation: "C1", TS: sent.TS, Text: "second"})
	require.NoError(t, err)
	reaction := wire.ReactionRequest{AttemptID: "journal-add", Conversation: "C1", TS: sent.TS, Name: "eyes"}
	_, err = f.m.React(t.Context(), f.login, reaction, true)
	require.NoError(t, err)
	reaction.AttemptID = "journal-repeat"
	_, err = f.m.React(t.Context(), f.login, reaction, true)
	require.NoError(t, err)
	reaction.AttemptID = "journal-remove"
	_, err = f.m.React(t.Context(), f.login, reaction, false)
	require.NoError(t, err)
	_, err = f.m.Delete(t.Context(), f.login, wire.MessageTarget{AttemptID: "journal-delete", Conversation: "C1", TS: sent.TS})
	require.NoError(t, err)
	entries, err := f.st.JournalEntries(t.Context(), b.Head, 100)
	require.NoError(t, err)
	var kinds []store.JournalKind
	for _, e := range entries {
		kinds = append(kinds, e.Kind)
		assert.Equal(t, sent.TS, e.TS)
		assert.Equal(t, self, e.AuthorID)
	}
	assert.Equal(t, []store.JournalKind{store.MessageCreated, store.MessageEdited, store.ReactionAdded, store.ReactionRemoved, store.MessageDeleted}, kinds)
	require.Len(t, entries, 5)
	assert.Equal(t, self, entries[2].ActorID)
	assert.Equal(t, "eyes", entries[2].Reaction)
}
