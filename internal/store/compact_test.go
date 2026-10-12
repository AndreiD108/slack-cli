package store

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompactReturnsFreedPagesAndEmptiesTheWAL(t *testing.T) {
	s, sc := withPurgeFixture(t)
	write(t, s, sc, func(tx *TeamTx) error {
		for i := range 2000 {
			if _, err := tx.UpsertMessage(Message{Conversation: "C1", TS: pts(1000 + i), Text: strings.Repeat("filler ", 40)}); err != nil {
				return err
			}
		}
		return nil
	})
	drainAll(t, s)
	write(t, s, sc, func(tx *TeamTx) error {
		_, err := tx.exec("DELETE FROM messages WHERE team_id = 'T1' AND ts >= ?", pts(1000))
		return err
	})
	before, err := s.Size()
	require.NoError(t, err)

	require.NoError(t, s.Compact(t.Context()))

	after, err := s.Size()
	require.NoError(t, err)
	assert.Less(t, after, before)
	fi, err := os.Stat(s.path + "-wal")
	if err == nil {
		assert.Zero(t, fi.Size(), "the WAL is truncated")
	}
	assert.Len(t, storedTS(t, s, "C1"), 8, "the fixture rows survive")
}
