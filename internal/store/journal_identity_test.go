package store

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJournalBoundariesAndRestart(t *testing.T) {
	dir := t.TempDir()
	now := time.Unix(1800000000, 0)
	s, err := Open(t.Context(), Options{Dir: dir, Now: func() time.Time { return now }})
	require.NoError(t, err)
	t.Cleanup(func() { _ = s.Close() })
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error { return tx.UpsertConversation(Conversation{ID: "C1", Kind: KindChannel}) })
	b, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	assert.True(t, b.StartedAt.Equal(now))
	assert.Zero(t, b.Head.Sequence)
	_, err = s.JournalAt(t.Context(), b.Head.JournalIdentity, now.Add(-time.Millisecond))
	require.ErrorIs(t, err, ErrJournalBeforeStart)
	pos, err := s.JournalAt(t.Context(), b.Head.JournalIdentity, now)
	require.NoError(t, err)
	assert.Equal(t, b.Head, pos)
	now = now.Add(-time.Hour)
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1700000000.000001", Text: "old Slack message"})
	now = b.StartedAt.Add(time.Second)
	write(t, s, sc, func(tx *TeamTx) error {
		for _, ts := range []string{"1700000000.000002", "1700000000.000003"} {
			if _, err := tx.UpsertMessage(Message{Conversation: "C1", TS: ts}); err != nil {
				return err
			}
		}
		inside, err := tx.Journal("U1")
		require.NoError(t, err)
		assert.Equal(t, int64(3), inside.Head.Sequence)
		boundary, err := tx.JournalAt(inside.Head.JournalIdentity, now)
		require.NoError(t, err)
		assert.Equal(t, int64(1), boundary.Sequence)
		return nil
	})
	entries := journalEntries(t, s, "T1")
	require.Len(t, entries, 3)
	assert.True(t, entries[0].RecordedAt.Equal(b.StartedAt), "clock cannot precede recording start")
	pos, err = s.JournalAt(t.Context(), b.Head.JournalIdentity, now)
	require.NoError(t, err)
	assert.Equal(t, entries[0].Sequence, pos.Sequence)
	page, err := s.JournalEntries(t.Context(), pos, 1)
	require.NoError(t, err)
	require.Len(t, page, 1)
	assert.Equal(t, entries[1], page[0])
	precise, err := s.JournalAt(t.Context(), b.Head.JournalIdentity, now.Add(time.Nanosecond))
	require.NoError(t, err)
	assert.Equal(t, entries[2].Sequence, precise.Sequence)
	pos.Sequence = page[0].Sequence
	page, err = s.JournalEntries(t.Context(), pos, 1)
	require.NoError(t, err)
	assert.Equal(t, entries[2:], page)
	require.NoError(t, s.Close())
	now = now.Add(-time.Hour)
	s, err = Open(t.Context(), Options{Dir: dir, Now: func() time.Time { return now }})
	require.NoError(t, err)
	assert.Equal(t, entries, journalEntries(t, s, "T1"), "notifications were never consumed")
	upsert(t, s, sc, Message{Conversation: "C1", TS: "1700000000.000004"})
	after := journalEntries(t, s, "T1")
	require.Len(t, after, 4)
	assert.Greater(t, after[3].Sequence, entries[2].Sequence)
	assert.True(t, after[3].RecordedAt.Equal(entries[2].RecordedAt), "clock regression across restart")
	pos, err = s.JournalAt(t.Context(), b.Head.JournalIdentity, entries[2].RecordedAt.Add(time.Millisecond))
	require.NoError(t, err)
	assert.Equal(t, after[3].Sequence, pos.Sequence)
}

func TestJournalIdentityPurgeAndRebind(t *testing.T) {
	s := openTest(t)
	fill(t, s, "T1")
	fill(t, s, "T2")
	b, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	other := journalEntries(t, s, "T2")
	require.NoError(t, s.Bind(t.Context(), Binding{TeamID: "T1", UserID: "U1", Login: "renewed", Generation: 2}))
	renewed, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	assert.Equal(t, b, renewed)
	for _, field := range []string{"archive", "team", "user", "epoch"} {
		p := b.Head
		switch field {
		case "archive":
			p.ArchiveID = "wrong"
		case "team":
			p.TeamID = "T2"
		case "user":
			p.UserID = "U2"
		case "epoch":
			p.Epoch = "wrong"
		}
		_, err := s.JournalEntries(t.Context(), p, 10)
		require.ErrorIs(t, err, ErrJournalIdentity)
	}
	future := b.Head
	future.Sequence++
	_, err = s.JournalEntries(t.Context(), future, 10)
	require.ErrorIs(t, err, ErrJournalPosition)
	wake := s.JournalChanged()
	_, err = s.Purge(t.Context(), "T1")
	require.NoError(t, err)
	select {
	case <-wake:
	default:
		t.Fatal("purge did not wake consumers")
	}
	_, err = s.JournalEntries(t.Context(), b.Head, 10)
	require.ErrorIs(t, err, ErrJournalIdentity)
	assert.Equal(t, other, journalEntries(t, s, "T2"))
	bind(t, s, "T1", 3)
	rebound, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	assert.NotEqual(t, b.Head.Epoch, rebound.Head.Epoch)
	_, err = s.JournalEntries(t.Context(), b.Head, 10)
	require.ErrorIs(t, err, ErrJournalIdentity)
	recreated := openTest(t)
	bind(t, recreated, "T1", 1)
	_, err = recreated.JournalEntries(t.Context(), b.Head, 10)
	require.ErrorIs(t, err, ErrJournalIdentity)
}

func TestCountJournalSelectionAndScope(t *testing.T) {
	s := openTest(t)
	fill(t, s, "T1")
	fill(t, s, "T2")
	b, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	other, err := s.Journal(t.Context(), "T2", "U1")
	require.NoError(t, err)
	write(t, s, Scope{TeamID: "T1", Generation: 1}, func(tx *TeamTx) error {
		start := b.Head
		start.Sequence = 0
		for _, tc := range []struct {
			kinds []JournalKind
			want  int64
		}{
			{[]JournalKind{MessageCreated}, 2},
			{[]JournalKind{ReactionAdded}, 1},
			{[]JournalKind{MessageCreated, ReactionAdded, MessageCreated}, 3},
			{[]JournalKind{MessageEdited}, 0},
			{nil, 0},
		} {
			n, err := tx.CountJournal(start, tc.kinds)
			require.NoError(t, err)
			assert.Equal(t, tc.want, n)
		}
		n, err := tx.CountJournal(b.Head, []JournalKind{MessageCreated, ReactionAdded})
		require.NoError(t, err)
		assert.Zero(t, n)
		if _, err := tx.AddReaction("C1", "1.000001", "wave", "U2"); err != nil {
			return err
		}
		n, err = tx.CountJournal(b.Head, []JournalKind{ReactionAdded})
		require.NoError(t, err)
		assert.Equal(t, int64(1), n, "count includes writes in this transaction")
		for _, field := range []string{"archive", "team", "user", "epoch", "negative", "future", "foreign sequence"} {
			p := b.Head
			want := ErrJournalIdentity
			switch field {
			case "archive":
				p.ArchiveID = "wrong"
			case "team":
				p.TeamID = "T2"
			case "user":
				p.UserID = "U2"
			case "epoch":
				p.Epoch = "wrong"
			case "negative":
				p.Sequence, want = -1, ErrJournalPosition
			case "future":
				p.Sequence, want = other.Head.Sequence+100, ErrJournalPosition
			case "foreign sequence":
				p.Sequence, want = other.Head.Sequence, ErrJournalPosition
			}
			_, err := tx.CountJournal(p, []JournalKind{MessageCreated})
			require.ErrorIs(t, err, want, field)
		}
		return nil
	})
}

func TestJournalMigrationDoesNotInventHistory(t *testing.T) {
	dir := t.TempDir()
	db, err := openDB(filepath.Join(dir, FileName), 1)
	require.NoError(t, err)
	require.NoError(t, migrate(t.Context(), db, migrations[:15], nil))
	for _, q := range []string{
		`INSERT INTO workspaces(team_id,host,updated_at) VALUES('T1','synthetic.slack.com',0)`,
		`INSERT INTO login_bindings(team_id,login,user_id,generation,bound_at) VALUES('T1','synthetic','U1',1,0)`,
		`INSERT INTO conversations(team_id,id,kind,updated_at) VALUES('T1','C1','channel',0)`,
		`INSERT INTO messages(team_id,conversation_id,ts,text,revision,updated_at) VALUES('T1','C1','1700000000.000001','existing',1,0)`,
	} {
		_, err := db.ExecContext(t.Context(), q)
		require.NoError(t, err)
	}
	require.NoError(t, db.Close())
	before := time.Now().Truncate(time.Millisecond)
	s := openAt(t, dir)
	b, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	assert.False(t, b.StartedAt.Before(before))
	assert.Zero(t, b.Head.Sequence)
	assert.Empty(t, journalEntries(t, s, "T1"))
	assert.Equal(t, "existing", getMessage(t, s, "1700000000.000001").Text)
	upsert(t, s, Scope{TeamID: "T1", Generation: 1}, Message{Conversation: "C1", TS: "1700000000.000001", Text: "changed"})
	assert.Equal(t, []JournalKind{MessageEdited}, journalKinds(journalEntries(t, s, "T1")))
}
