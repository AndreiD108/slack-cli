package store

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestThreadTSUsesTheThreadIndex(t *testing.T) {
	s := withThreads(t)
	rows, err := s.Reader().QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+threadTSQuery, "T1", "C1", hts(6), "T1", "C1", hts(6))
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	indexed := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		indexed = indexed || strings.Contains(detail, "USING INDEX messages_thread")
	}
	require.NoError(t, rows.Err())
	assert.True(t, indexed, "thread lookup must not scan the conversation")
}

func TestThreadTSPreservesParentAndExcludesTombstones(t *testing.T) {
	for _, parentThread := range []string{"", hts(6), hts(1)} {
		t.Run("parent-thread-"+parentThread, func(t *testing.T) {
			s := withThreads(t)
			require.NoError(t, s.Write(t.Context(), func(tx *Tx) error {
				_, err := tx.SQL().ExecContext(t.Context(), "UPDATE messages SET thread_ts=NULLIF(?, '') WHERE team_id='T1' AND conversation_id='C1' AND ts=?", parentThread, hts(6))
				return err
			}))
			got, err := s.ThreadTS(t.Context(), "T1", "C1", hts(6))
			require.NoError(t, err)
			assert.Equal(t, []string{hts(6), hts(7)}, got)
			require.NoError(t, s.Write(t.Context(), func(tx *Tx) error {
				_, err := tx.SQL().ExecContext(t.Context(), "UPDATE messages SET deleted=1 WHERE team_id='T1' AND conversation_id='C1' AND ts=?", hts(6))
				return err
			}))
			got, err = s.ThreadTS(t.Context(), "T1", "C1", hts(6))
			require.NoError(t, err)
			assert.Equal(t, []string{hts(7)}, got)
		})
	}
}
