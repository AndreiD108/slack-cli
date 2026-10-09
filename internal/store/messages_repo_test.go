package store

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// withChannel binds T1 and stores joined public channel C1.
func withChannel(t *testing.T) (*Store, Scope) {
	t.Helper()
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error {
		return tx.UpsertConversation(Conversation{ID: "C1", Kind: KindChannel, Name: "general", Joined: true})
	})
	drainAll(t, s)
	select {
	case <-s.Changed():
	default:
	}
	return s, sc
}

// drainAll acks every pending change, as the consumer would.
func drainAll(t *testing.T, s *Store) []Change {
	t.Helper()
	changes, err := s.PendingChanges(t.Context(), 10_000)
	require.NoError(t, err)
	ids := make([]int64, len(changes))
	for i, c := range changes {
		ids[i] = c.ID
	}
	require.NoError(t, s.Write(t.Context(), func(tx *Tx) error { return tx.AckChanges(ids) }))
	return changes
}

func upsert(t *testing.T, s *Store, sc Scope, m Message) bool {
	t.Helper()
	var changed bool
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		changed, err = tx.UpsertMessage(m)
		return err
	})
	return changed
}

func getMessage(t *testing.T, s *Store, ts string) Message {
	t.Helper()
	m, err := s.Message(t.Context(), "T1", "C1", ts)
	require.NoError(t, err)
	return m
}

func ops(changes []Change) []Op {
	out := make([]Op, len(changes))
	for i, c := range changes {
		out[i] = c.Op
	}
	return out
}

func TestUpsertMessageIdempotent(t *testing.T) {
	s, sc := withChannel(t)
	m := Message{
		Conversation: "C1", TS: "1700000000.000100", User: "B1", Text: "hi", BotName: "Deploy Bot",
		Attachments: json.RawMessage(`[{"kind":"card","title":"T"}]`), BotPost: true,
	}
	assert.True(t, upsert(t, s, sc, m))
	assert.False(t, upsert(t, s, sc, m), "replay changes nothing")
	got := getMessage(t, s, m.TS)
	assert.Equal(t, int64(1), got.Revision)
	assert.Equal(t, "hi", got.Text)
	assert.Equal(t, "Deploy Bot", got.BotName)
	assert.JSONEq(t, `[{"kind":"card","title":"T"}]`, string(got.Attachments))
	assert.True(t, got.BotPost)
	assert.Equal(t, []Op{OpInsert}, ops(drainAll(t, s)))

	m.BotName = "Deploy Bot v2"
	assert.True(t, upsert(t, s, sc, m), "a bot rename is content")
	m.Attachments = nil
	assert.True(t, upsert(t, s, sc, m), "attachments gone is content")
	assert.Equal(t, int64(3), getMessage(t, s, m.TS).Revision)
	assert.Nil(t, getMessage(t, s, m.TS).Attachments)
}

func TestUpsertMessageEditOrdering(t *testing.T) {
	s, sc := withChannel(t)
	base := Message{Conversation: "C1", TS: "1700000000.000100", User: "U1", Text: "v1"}
	upsert(t, s, sc, base)

	v3 := base
	v3.Text, v3.EditedTS = "v3", "1700000300.000000"
	assert.True(t, upsert(t, s, sc, v3))

	v2 := base
	v2.Text, v2.EditedTS = "v2", "1700000200.000000"
	assert.False(t, upsert(t, s, sc, v2), "an older edit never overwrites a newer one")
	assert.False(t, upsert(t, s, sc, base), "the unedited original never overwrites an edit")

	got := getMessage(t, s, base.TS)
	assert.Equal(t, "v3", got.Text)
	assert.Equal(t, int64(2), got.Revision)
	assert.Equal(t, []Op{OpInsert, OpEdit}, ops(drainAll(t, s)))
}

func TestRevisionIncrementsOnEveryRowWrite(t *testing.T) {
	s, sc := withChannel(t)
	m := Message{Conversation: "C1", TS: "1700000000.000100", ThreadTS: "1700000000.000100", Text: "parent"}
	upsert(t, s, sc, m)
	m.ReplyCount, m.LatestReply = 1, "1700000001.000000"
	upsert(t, s, sc, m)
	m.ReplyCount, m.LatestReply = 2, "1700000002.000000"
	upsert(t, s, sc, m)
	assert.Equal(t, int64(3), getMessage(t, s, m.TS).Revision)
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", m.TS, ""); return err })
	assert.Equal(t, int64(4), getMessage(t, s, m.TS).Revision)
}

func TestDeleteMessageLeavesTombstone(t *testing.T) {
	s, sc := withChannel(t)
	m := Message{
		Conversation: "C1", TS: "1700000000.000200", ThreadTS: "1700000000.000100", User: "U1", Text: "secret",
		BotName: "bot", Attachments: json.RawMessage(`[{"kind":"card","text":"secret"}]`), Files: json.RawMessage(`[{"id":"F1"}]`),
	}
	upsert(t, s, sc, m)
	write(t, s, sc, func(tx *TeamTx) error {
		if err := tx.SetReactions("C1", m.TS, []Reaction{{Name: "eyes", User: "U2"}}); err != nil {
			return err
		}
		return tx.SetFiles("C1", m.TS, []File{{ID: "F1", Name: "a.txt"}})
	})
	drainAll(t, s)

	var changed bool
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		changed, err = tx.DeleteMessage("C1", m.TS, "")
		return err
	})
	assert.True(t, changed)
	got := getMessage(t, s, m.TS)
	assert.True(t, got.Deleted)
	assert.Empty(t, got.Text)
	assert.Empty(t, got.BotName)
	assert.Nil(t, got.Attachments, "the summaries lose the body too")
	assert.Nil(t, got.Files)
	assert.Equal(t, "1700000000.000100", got.ThreadTS, "tombstone keeps its thread for gap reasoning")
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM reactions"))
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM files"))
	changes := drainAll(t, s)
	require.Len(t, changes, 1)
	assert.Equal(t, OpDelete, changes[0].Op)
	assert.Equal(t, "1700000000.000100", changes[0].ThreadTS)

	assert.False(t, upsert(t, s, sc, m), "a replay never resurrects a tombstone")
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", m.TS, ""); return err })
	assert.Empty(t, drainAll(t, s), "a repeated delete changes nothing")
}

func TestDeleteBeforeInsertStoresTombstone(t *testing.T) {
	s, sc := withChannel(t)
	write(t, s, sc, func(tx *TeamTx) error { _, err := tx.DeleteMessage("C1", "1700000000.000300", ""); return err })
	assert.False(t, upsert(t, s, sc, Message{Conversation: "C1", TS: "1700000000.000300", Text: "late"}))
	assert.True(t, getMessage(t, s, "1700000000.000300").Deleted)
}

func TestPendingRowCommitsWithItsChange(t *testing.T) {
	s, sc := withChannel(t)
	boom := errors.New("boom")
	err := s.WriteTeam(t.Context(), sc, func(tx *TeamTx) error {
		if _, err := tx.UpsertMessage(Message{Conversation: "C1", TS: "1700000000.000100", Text: "x"}); err != nil {
			return err
		}
		return boom
	})
	require.ErrorIs(t, err, boom)
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM messages"))
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM pending_changes"), "a rolled-back change leaves no pending row")
	select {
	case <-s.Changed():
		t.Fatal("no signal after a rollback")
	default:
	}

	upsert(t, s, sc, Message{Conversation: "C1", TS: "1700000000.000100", Text: "x"})
	select {
	case <-s.Changed():
	default:
		t.Fatal("a committed change signals the consumer")
	}
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM pending_changes WHERE op = 'insert'"))
}

func TestReactionsAndFilesReplace(t *testing.T) {
	s, sc := withChannel(t)
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1700000000.000100", Text: "x"})
	write(t, s, sc, func(tx *TeamTx) error {
		if err := tx.SetReactions("C1", "1700000000.000100", []Reaction{{"eyes", "U1"}, {"eyes", "U2"}}); err != nil {
			return err
		}
		return tx.SetReactions("C1", "1700000000.000100", []Reaction{{"tada", "U1"}})
	})
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM reactions WHERE name = 'tada'"))
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM reactions"))
	// One file shared into two messages is two rows.
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1700000000.000200", Text: "y"})
	write(t, s, sc, func(tx *TeamTx) error {
		if err := tx.SetFiles("C1", "1700000000.000100", []File{{ID: "F1"}}); err != nil {
			return err
		}
		return tx.SetFiles("C1", "1700000000.000200", []File{{ID: "F1"}})
	})
	assert.Equal(t, 2, count(t, s, "SELECT COUNT(*) FROM files WHERE id = 'F1'"))
}

func TestCompareTS(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"", "", 0},
		{"", "1.0", -1},
		{"1700000000.000100", "1700000000.000100", 0},
		{"1700000000.000100", "1700000000.0002", -1},
		{"1700000000.1", "1700000000.000200", 1},
		{"999999999.999999", "1000000000.000000", -1},
	} {
		assert.Equal(t, c.want, compareTS(c.a, c.b), "%q vs %q", c.a, c.b)
	}
}
