package store

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func journalEntries(t *testing.T, s *Store, team string) []JournalEntry {
	t.Helper()
	b, err := s.Journal(t.Context(), team, "U1")
	require.NoError(t, err)
	b.Head.Sequence = 0
	entries, err := s.JournalEntries(t.Context(), b.Head, 1000)
	require.NoError(t, err)
	return entries
}

func journalKinds(entries []JournalEntry) []JournalKind {
	out := make([]JournalKind, len(entries))
	for i, e := range entries {
		out[i] = e.Kind
	}
	return out
}

func TestJournalSemanticTransitions(t *testing.T) {
	s, sc := withChannel(t)
	m := Message{
		Conversation: "C1", TS: "1700000000.000001", User: "U2", Text: "first",
		Attachments: json.RawMessage(`[{"kind":"card","title":"first"}]`),
		Files:       json.RawMessage(`[{"id":"F1","title":"one","url_private":"https://files.test/old"}]`),
	}
	upsert(t, s, sc, m)
	upsert(t, s, sc, m)
	m.ReplyCount, m.LatestReply, m.ThreadTS, m.BotPost = 1, "1700000001.000001", m.TS, true
	upsert(t, s, sc, m)
	m.EditedTS = "1700000002.000001"
	m.Attachments = json.RawMessage(`[{"title":"first", "kind":"card"}]`)
	m.Files = json.RawMessage(`[{"title":"one","id":"F1","url_private":"https://files.test/new","shares":{}}]`)
	upsert(t, s, sc, m)
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.SetThreadState("C1", m.TS, 2, "1700000003.000001"); return err })
	require.Equal(t, []JournalKind{MessageCreated}, journalKinds(journalEntries(t, s, "T1")))
	m.Text = "second"
	upsert(t, s, sc, m)
	m.Attachments = json.RawMessage(`[{"kind":"card","title":"second"}]`)
	upsert(t, s, sc, m)
	m.Files = json.RawMessage(`[{"id":"F2","title":"two"}]`)
	upsert(t, s, sc, m)
	older := m
	older.Text, older.EditedTS = "stale", "1700000001.000001"
	upsert(t, s, sc, older)
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.DeleteMessage("C1", m.TS, "")
		return err
	})
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", m.TS, ""); return err })
	upsert(t, s, sc, m)
	entries := journalEntries(t, s, "T1")
	assert.Equal(t, []JournalKind{MessageCreated, MessageEdited, MessageEdited, MessageEdited, MessageDeleted}, journalKinds(entries))
	last := entries[len(entries)-1]
	assert.Equal(t, "U2", last.AuthorID)
	assert.Equal(t, m.TS, last.ThreadTS)
	assert.Empty(t, getMessage(t, s, m.TS).Text)
}

func TestJournalReactionDiffs(t *testing.T) {
	s, sc := withChannel(t)
	m := Message{Conversation: "C1", TS: "1700000000.000002", ThreadTS: "1700000000.000001", User: "U2", Text: "reply"}
	set := func(rs []Reaction) {
		write(t, s, sc, func(tx *TeamTx) error { _, err := tx.WriteMessage(m, rs, nil); return err })
	}
	set([]Reaction{{"eyes", "U1"}, {"eyes", "U2"}})
	set([]Reaction{{"eyes", "U2"}, {"eyes", "U1"}, {"eyes", "U1"}})
	set([]Reaction{{"eyes", "U2"}, {"tada", "U1"}})
	write(t, s, sc, func(tx *TeamTx) error {
		if _, err := tx.AddReaction("C1", m.TS, "tada", "U1"); err != nil {
			return err
		}
		if _, err := tx.RemoveReaction("C1", m.TS, "eyes", "U1"); err != nil {
			return err
		}
		// An edit with no reaction snapshot must keep the existing pairs.
		_, err := tx.EditMessage(m, nil)
		return err
	})
	entries := journalEntries(t, s, "T1")
	assert.Equal(t, []JournalKind{MessageCreated, ReactionAdded, ReactionAdded, ReactionRemoved, ReactionAdded}, journalKinds(entries))
	require.Len(t, entries, 5)
	assert.Equal(t, "U1", entries[3].ActorID)
	assert.Equal(t, "eyes", entries[3].Reaction)
	assert.Equal(t, m.ThreadTS, entries[3].ThreadTS)
	set(nil)
	assert.Equal(t, []JournalKind{MessageCreated, ReactionAdded, ReactionAdded, ReactionRemoved, ReactionAdded, ReactionRemoved, ReactionRemoved}, journalKinds(journalEntries(t, s, "T1")))
	// Deletion cleans up children but is not a user removing reactions.
	set([]Reaction{{"eyes", "U2"}})
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", m.TS, ""); return err })
	set([]Reaction{{"eyes", "U1"}})
	require.Len(t, journalEntries(t, s, "T1"), 9)
}

func TestJournalRollbackAndSignals(t *testing.T) {
	s, sc := withChannel(t)
	wake := s.JournalChanged()
	boom := errors.New("rollback")
	m := Message{Conversation: "C1", TS: "1700000000.000001", Text: "first"}
	require.ErrorIs(t, s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
		if _, err := tx.WriteMessage(m, []Reaction{{"eyes", "U1"}}, nil); err != nil {
			return err
		}
		return boom
	}), boom)
	assert.Empty(t, journalEntries(t, s, "T1"))
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM messages"))
	select {
	case <-wake:
		t.Fatal("rollback signaled")
	default:
	}
	upsert(t, s, sc, m)
	select {
	case <-wake:
	default:
		t.Fatal("commit did not signal")
	}
	wake = s.JournalChanged()
	upsert(t, s, sc, m)
	select {
	case <-wake:
		t.Fatal("replay signaled")
	default:
	}
	// Search acknowledgement and years without any consumer do not remove history.
	drainAll(t, s)
	s.now = func() time.Time { return time.Now().AddDate(10, 0, 0) }
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.exec(`INSERT INTO read_markers (team_id,conversation_id,last_read,updated_at) VALUES (?, ?, ?, ?)`, tx.team, "C1", m.TS, tx.now.UnixMilli())
		return err
	})
	require.Len(t, journalEntries(t, s, "T1"), 1)
}

func TestJournalUnknownDeleteAndRollbackExistingChanges(t *testing.T) {
	s, sc := withChannel(t)
	m := Message{Conversation: "C1", TS: "1700000000.000001", Text: "first"}
	upsert(t, s, sc, m)
	before := journalEntries(t, s, "T1")
	boom := errors.New("rollback")
	require.ErrorIs(t, s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
		m.Text = "edit"
		if _, err := tx.UpsertMessage(m); err != nil {
			return err
		}
		if _, err := tx.AddReaction("C1", m.TS, "eyes", "U1"); err != nil {
			return err
		}
		if _, err := tx.DeleteMessage("C1", m.TS, ""); err != nil {
			return err
		}
		return boom
	}), boom)
	assert.Equal(t, before, journalEntries(t, s, "T1"))
	assert.Equal(t, "first", getMessage(t, s, m.TS).Text)
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", "1700000009.000001", m.TS); return err })
	entries := journalEntries(t, s, "T1")
	require.Len(t, entries, 2)
	assert.Equal(t, MessageDeleted, entries[1].Kind)
	assert.Equal(t, m.TS, entries[1].ThreadTS)
}
