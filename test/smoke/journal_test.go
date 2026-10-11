//go:build smoke

package smoke

import (
	"testing"

	"github.com/AndreiD108/slack-cli/test/smoke/harness"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func assertJournalKinds(t *testing.T, l *harness.Lane, conversation, ts string, want []string) {
	t.Helper()
	rows, err := openArchive(t, l).QueryContext(t.Context(), "SELECT event_type FROM change_journal WHERE team_id = ? AND conversation_id = ? AND ts = ? ORDER BY sequence", harness.TeamID, conversation, ts)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var got []string
	for rows.Next() {
		var kind string
		require.NoError(t, rows.Scan(&kind))
		got = append(got, kind)
	}
	require.NoError(t, rows.Err())
	assert.Equal(t, want, got)
}
