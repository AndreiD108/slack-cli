package reads

import (
	"testing"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/stretchr/testify/require"
)

func TestJournalCurrentContentTombstoneAndMissing(t *testing.T) {
	r, s := seeded(t)
	s.UserID = "U1"
	s.FeedLive = false
	bounds, err := r.Store.Journal(t.Context(), team, "U1")
	require.NoError(t, err)
	start := bounds.Head
	start.Sequence = 0
	events, err := r.Store.JournalEntries(t.Context(), start, 1)
	require.NoError(t, err)
	require.Len(t, events, 1)
	first, fresh, err := r.JournalEvents(t.Context(), s, start.JournalIdentity, events)
	require.NoError(t, err)
	require.Len(t, fresh, 1)
	require.Equal(t, "hydrating", fresh[0].State)
	require.Equal(t, "message 1", first[0].Message.Text)
	write(t, r.Store, func(tx *store.TeamTx) error {
		_, err := tx.UpsertMessage(store.Message{Conversation: "C1", TS: ts(1), User: "U2", Text: "new current body"})
		return err
	})
	current, _, err := r.JournalEvents(t.Context(), s, start.JournalIdentity, events)
	require.NoError(t, err)
	require.Equal(t, first[0].EventID, current[0].EventID)
	require.Equal(t, "message_created", current[0].EventType)
	require.Equal(t, "new current body", current[0].Message.Text)
	write(t, r.Store, func(tx *store.TeamTx) error { _, err := tx.DeleteMessage("C1", ts(1), "1900000000.000001"); return err })
	deleted, _, err := r.JournalEvents(t.Context(), s, start.JournalIdentity, events)
	require.NoError(t, err)
	require.True(t, deleted[0].Message.Deleted)
	require.Empty(t, deleted[0].Message.Text)
	require.Equal(t, first[0].EventID, deleted[0].EventID)
	events[0].TS = "1900000000.000001"
	missing, coverage, err := r.JournalEvents(t.Context(), s, start.JournalIdentity, events)
	require.NoError(t, err)
	require.Nil(t, missing[0].Message)
	require.Equal(t, events[0].TS, missing[0].TS)
	require.Len(t, coverage, 1)
	foreign := start.JournalIdentity
	foreign.ArchiveID = "other"
	_, _, err = r.JournalEvents(t.Context(), s, foreign, events)
	require.Equal(t, failure.Conflict, failure.From(err).Class)
}
