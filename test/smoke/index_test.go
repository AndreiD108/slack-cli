//go:build smoke

package smoke

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/search/chunker"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testIndexChunksEveryStoredMessage waits for the crawl, then reads the
// archive read-only until the index has drained: every stored message is in
// a chunk, and each tier's full-text table holds exactly that tier's chunks.
func testIndexChunksEveryStoredMessage(t *testing.T) {
	l := harness.NewLane(t)
	waitSyncIdle(t, l)
	db := openArchive(t, l)

	var messages, uncovered, pending, chunks int
	require.Eventually(t, func() bool {
		// One statement is one snapshot: a message and its queued change
		// commit together, and the index acks a change with its chunks.
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT
				(SELECT COUNT(*) FROM messages WHERE team_id = ?1 AND deleted = 0),
				(SELECT COUNT(*) FROM messages m WHERE m.team_id = ?1 AND m.deleted = 0 AND NOT EXISTS
					(SELECT 1 FROM chunk_messages c WHERE c.team_id = m.team_id
					AND c.conversation_id = m.conversation_id AND c.ts = m.ts)),
				(SELECT COUNT(*) FROM pending_changes WHERE team_id = ?1),
				(SELECT COUNT(*) FROM chunks WHERE team_id = ?1)`, harness.TeamID).
			Scan(&messages, &uncovered, &pending, &chunks))
		if pending == 0 {
			require.Zero(t, uncovered, "messages in no chunk with nothing left to index")
		}
		return pending == 0
	}, 2*time.Minute, time.Second, "the index never drained: %d changes queued", pending)
	assert.Positive(t, messages)
	assert.Positive(t, chunks)

	var version int
	require.NoError(t, db.QueryRowContext(t.Context(), "SELECT version FROM chunker_versions WHERE team_id = ?",
		harness.TeamID).Scan(&version))
	assert.Equal(t, chunker.Version, version)
	for _, tier := range []string{"joined", "unjoined"} {
		var stored, indexed int
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT
				(SELECT COUNT(*) FROM chunks WHERE tier = ?),
				(SELECT COUNT(*) FROM chunks_fts_`+tier+`_docsize d JOIN chunks c ON c.id = d.id WHERE c.tier = ?)`,
			tier, tier).Scan(&stored, &indexed))
		assert.Equal(t, stored, indexed, "%s full-text table holds the tier's chunks", tier)
	}
}
