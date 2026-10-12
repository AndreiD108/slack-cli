package store

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
)

func pts(sec int) string { return fmt.Sprintf("17000%05d.000000", sec) }

const (
	memberCut   = 100
	unjoinedCut = 200
)

func purgeCuts() Cutoffs { return Cutoffs{Member: pts(memberCut), Unjoined: pts(unjoinedCut)} }

// withPurgeFixture stores joined channel C1, unjoined channel C2, and DM D1
// with messages on both sides of the cutoffs.
func withPurgeFixture(t *testing.T) (*Store, Scope) {
	t.Helper()
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *TeamTx) error {
		for _, c := range []Conversation{
			{ID: "C1", Kind: KindChannel, Name: "general"},
			{ID: "C2", Kind: KindChannel, Name: "random"},
			{ID: "D1", Kind: KindDM, DMUserID: "U2"},
		} {
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		if _, err := tx.SetMembership("C1", true); err != nil {
			return err
		}
		msgs := []Message{
			{Conversation: "C1", TS: pts(50), Text: "old single"},
			{Conversation: "C1", TS: pts(150), Text: "new single"},
			// thread kept by a reply after the cutoff, old reply included
			{Conversation: "C1", TS: pts(10), ThreadTS: pts(10), ReplyCount: 2, LatestReply: pts(120), Text: "kept parent"},
			{Conversation: "C1", TS: pts(20), ThreadTS: pts(10), Text: "kept old reply"},
			{Conversation: "C1", TS: pts(120), ThreadTS: pts(10), Text: "kept new reply"},
			// thread wholly older than the cutoff
			{Conversation: "C1", TS: pts(30), ThreadTS: pts(30), ReplyCount: 1, LatestReply: pts(40), Text: "gone parent"},
			{Conversation: "C1", TS: pts(40), ThreadTS: pts(30), Text: "gone reply"},
			// replies not stored yet, latest one after the cutoff
			{Conversation: "C1", TS: pts(60), ThreadTS: pts(60), ReplyCount: 3, LatestReply: pts(300), Text: "pending parent"},
			{Conversation: "C2", TS: pts(150), Text: "unjoined old"},
			{Conversation: "C2", TS: pts(250), Text: "unjoined new"},
			{Conversation: "D1", TS: pts(90), Text: "dm old"},
			{Conversation: "D1", TS: pts(110), Text: "dm new"},
		}
		for _, m := range msgs {
			if _, err := tx.UpsertMessage(m); err != nil {
				return err
			}
		}
		if _, err := tx.AddReaction("C1", pts(50), "eyes", "U2"); err != nil {
			return err
		}
		_, err := tx.AddReaction("C1", pts(150), "eyes", "U2")
		return err
	})
	drainAll(t, s)
	return s, sc
}

func setCoverage(tx *TeamTx, conv, oldest, newest, state string) error {
	_, err := tx.exec(`INSERT INTO coverage (team_id, conversation_id, oldest_ts, newest_ts, state, updated_at)
		VALUES ('T1', ?, ?, ?, ?, 0) ON CONFLICT DO UPDATE SET oldest_ts = excluded.oldest_ts,
		newest_ts = excluded.newest_ts, state = excluded.state`, conv, oldest, newest, state)
	return err
}

func purge(t *testing.T, s *Store, sc Scope, c Cutoffs) AgePurged {
	t.Helper()
	var out AgePurged
	write(t, s, sc, func(tx *TeamTx) error {
		var err error
		out, err = tx.PurgeOlder(c)
		return err
	})
	return out
}

func storedTS(t *testing.T, s *Store, conv string) []string {
	t.Helper()
	rows, err := s.Reader().QueryContext(t.Context(), "SELECT ts FROM messages WHERE team_id = 'T1' AND conversation_id = ? ORDER BY ts", conv)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var ts string
		require.NoError(t, rows.Scan(&ts))
		out = append(out, ts)
	}
	require.NoError(t, rows.Err())
	return out
}

func TestPurgeOlderKeepsThreadsWholeAndUsesEachKindsCutoff(t *testing.T) {
	s, sc := withPurgeFixture(t)
	got := purge(t, s, sc, purgeCuts())

	assert.Equal(t, int64(5), got.Messages)
	assert.Equal(t, int64(2), got.ThreadsKept, "the reply-kept thread and the latest_reply-kept parent")
	assert.Equal(t, []string{pts(10), pts(20), pts(60), pts(120), pts(150)}, storedTS(t, s, "C1"))
	assert.Equal(t, []string{pts(250)}, storedTS(t, s, "C2"), "unjoined cutoff is later than the member one")
	assert.Equal(t, []string{pts(110)}, storedTS(t, s, "D1"))
	assert.Equal(t, map[string]string{"C1": pts(memberCut), "C2": pts(unjoinedCut), "D1": pts(memberCut)}, got.Cutoffs)

	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM reactions WHERE team_id = 'T1'"), "the purged message's reaction went with it")
	assert.Zero(t, count(t, s, `SELECT COUNT(*) FROM change_journal WHERE team_id = 'T1'
		AND conversation_id = 'C1' AND ts IN (?, ?, ?)`, pts(50), pts(30), pts(40)))
	assert.Equal(t, 1, count(t, s, `SELECT COUNT(*) FROM change_journal WHERE team_id = 'T1' AND conversation_id = 'C1'
		AND ts = ? AND event_type = 'reaction_added'`, pts(150)))
}

func TestPurgeOlderRemovesChunksAndQueuesRebuilds(t *testing.T) {
	s, sc := withPurgeFixture(t)
	write(t, s, sc, func(tx *TeamTx) error {
		for i, c := range []struct{ conv, ts, text string }{
			{"C1", pts(50), "zebracrossing"},
			{"C1", pts(150), "giraffeneck"},
		} {
			id := int64(i + 1)
			if _, err := tx.exec(`INSERT INTO chunks (id, team_id, conversation_id, container, container_key, ordinal,
				conversation_kind, tier, ts_min, ts_max, text, token_count, hash)
				VALUES (?, 'T1', ?, 'timeline', ?, 0, 'channel', 'joined', ?, ?, ?, 1, 'h')`, id, c.conv, c.ts, c.ts, c.ts, c.text); err != nil {
				return err
			}
			if _, err := tx.exec(`INSERT INTO chunk_messages (chunk_id, team_id, conversation_id, ts, revision)
				VALUES (?, 'T1', ?, ?, 1)`, id, c.conv, c.ts); err != nil {
				return err
			}
		}
		return nil
	})
	purge(t, s, sc, purgeCuts())

	fts := func(word string) int {
		return count(t, s, "SELECT COUNT(*) FROM chunks_fts_joined WHERE chunks_fts_joined MATCH ?", word)
	}
	assert.Zero(t, fts("zebracrossing"), "purged text leaves the full-text index in the same commit")
	assert.Equal(t, 1, fts("giraffeneck"))
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM chunk_messages WHERE chunk_id = 1"))

	changes := drainAll(t, s)
	rebuilt := map[string]bool{}
	for _, c := range changes {
		if c.Op == OpRebuild {
			rebuilt[c.ConversationID] = true
		}
	}
	assert.Equal(t, map[string]bool{"C1": true, "C2": true, "D1": true}, rebuilt)
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM embed_backlog WHERE team_id = 'T1' AND op = 'reset'"))

	again := purge(t, s, sc, purgeCuts())
	assert.Zero(t, again.Messages, "unchanged cutoffs delete nothing more")
	assert.Equal(t, int64(2), again.ThreadsKept)
	assert.Empty(t, drainAll(t, s), "nothing deleted, nothing to rebuild")
	assert.Equal(t, 1, count(t, s, "SELECT COUNT(*) FROM embed_backlog WHERE team_id = 'T1' AND op = 'reset'"))
}

func TestPurgeOlderUnjoinedAllEmptiesUnjoinedChannels(t *testing.T) {
	s, sc := withPurgeFixture(t)
	write(t, s, sc, func(tx *TeamTx) error {
		if err := setCoverage(tx, "C2", pts(150), pts(250), string(coverage.Stale)); err != nil {
			return err
		}
		if _, err := tx.exec(`UPDATE coverage SET history_exhausted = 1, last_rescan_at = 5
			WHERE team_id = 'T1' AND conversation_id = 'C2'`); err != nil {
			return err
		}
		if err := tx.SetCheckpoint("C2", HistoryCheckpoint, `{"pass":"rescan"}`); err != nil {
			return err
		}
		return tx.SetCheckpoint("C2", RepliesCheckpoint(pts(250)), pts(260))
	})
	c := purgeCuts()
	c.UnjoinedAll = true
	got := purge(t, s, sc, c)

	assert.Empty(t, storedTS(t, s, "C2"), "every unjoined message goes, the newest included")
	assert.NotContains(t, got.Cutoffs, "C2")
	row := coverageOf(t, s, "C2")
	assert.Empty(t, row.OldestTS)
	assert.Empty(t, row.NewestTS)
	assert.False(t, row.HistoryExhausted)
	assert.True(t, row.LastRescanAt.IsZero())
	assert.Zero(t, count(t, s, "SELECT COUNT(*) FROM checkpoints WHERE team_id = 'T1' AND conversation_id = 'C2'"))
	assert.Equal(t, []string{pts(10), pts(20), pts(60), pts(120), pts(150)}, storedTS(t, s, "C1"), "joined channels keep the member cutoff")
}

func TestPurgeOlderClampsCoverageThatReachedBelowTheCutoff(t *testing.T) {
	s, sc := withPurgeFixture(t)
	write(t, s, sc, func(tx *TeamTx) error {
		for _, q := range []struct{ conv, oldest, newest, state string }{
			{"C1", pts(5), pts(150), string(coverage.Current)},
			{"D1", pts(105), pts(110), string(coverage.Hydrating)},
			{"C2", pts(150), pts(160), string(coverage.Stale)},
		} {
			if err := setCoverage(tx, q.conv, q.oldest, q.newest, q.state); err != nil {
				return err
			}
		}
		return nil
	})
	purge(t, s, sc, purgeCuts())

	c1 := coverageOf(t, s, "C1")
	assert.Equal(t, pts(memberCut), c1.OldestTS)
	assert.True(t, c1.HistoryExhausted)
	assert.True(t, c1.HistoryCapped)
	assert.False(t, coverage.HistoryPending(&c1, true, pts(memberCut)), "a range that reached the cutoff stays done")

	d1 := coverageOf(t, s, "D1")
	assert.Equal(t, pts(105), d1.OldestTS, "hydration inside the kept range is untouched")
	assert.False(t, d1.HistoryExhausted)
	assert.Equal(t, coverage.Hydrating, d1.State)

	c2 := coverageOf(t, s, "C2")
	assert.Equal(t, pts(160), c2.OldestTS, "a range wholly below the cutoff ends at its newest bound")
	assert.True(t, c2.HistoryCapped)
	assert.False(t, coverage.HistoryPending(&c2, false, pts(unjoinedCut)))
}

func TestPurgedJournalPositionsStayValid(t *testing.T) {
	s, sc := withPurgeFixture(t)
	b, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	head := b.Head
	var oldest JournalPosition
	for _, e := range journalEntries(t, s, "T1") {
		if e.Conversation == "C1" && e.TS == pts(50) && e.Kind == ReactionAdded {
			oldest = head
			oldest.Sequence = e.Sequence
		}
	}
	require.NotZero(t, oldest.Sequence)
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.exec("DELETE FROM change_journal WHERE team_id = 'T1' AND sequence > ?", oldest.Sequence)
		return err
	})
	purge(t, s, sc, purgeCuts())

	after, err := s.Journal(t.Context(), "T1", "U1")
	require.NoError(t, err)
	assert.Equal(t, oldest.Sequence, after.Head.Sequence, "the head does not move back past a purged tail")
	write(t, s, sc, func(tx *TeamTx) error {
		require.NoError(t, tx.ValidateJournalPosition(oldest), "a position at a purged row stays valid")
		bogus := oldest
		bogus.Sequence = head.Sequence + 100
		assert.ErrorIs(t, tx.ValidateJournalPosition(bogus), ErrJournalPosition)
		return nil
	})
	entries, err := s.JournalEntries(t.Context(), oldest, 10)
	require.NoError(t, err)
	assert.Empty(t, entries)
}

func TestPurgedJournalTailKeepsRecordingTimesMonotonic(t *testing.T) {
	s, sc := withPurgeFixture(t)
	ahead := time.Now().Add(24 * time.Hour).Truncate(time.Millisecond)
	s.now = func() time.Time { return ahead }
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.AddReaction("C1", pts(50), "tada", "U2")
		return err
	})
	purge(t, s, sc, purgeCuts())
	require.NotContains(t, storedTS(t, s, "C1"), pts(50), "the newest journal row went with its message")

	s.now = time.Now
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.AddReaction("C1", pts(150), "tada", "U2")
		return err
	})
	entries := journalEntries(t, s, "T1")
	last := entries[len(entries)-1]
	require.Equal(t, pts(150), last.TS)
	assert.False(t, last.RecordedAt.Before(ahead), "a clock behind the purged tail does not record earlier times")
}
