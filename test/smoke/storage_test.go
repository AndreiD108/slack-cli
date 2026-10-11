//go:build smoke

package smoke

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testArchiveFileAndPurge checks the daemon's database is private and that
// --purge-workspace frees the team and rebinds the live login. The purge is
// local: it sends nothing to Slack.
func testArchiveFileAndPurge(t *testing.T) {
	l := harness.NewLane(t)
	dataDir := l.Doc("paths")["data_dir"].(string)
	for name, want := range map[string]os.FileMode{
		"":                      0o700,
		store.FileName:          0o600,
		store.FileName + "-wal": 0o600,
	} {
		fi, err := os.Stat(filepath.Join(dataDir, name))
		require.NoError(t, err, "%q in the data dir", name)
		assert.Equal(t, want, fi.Mode().Perm(), "%q in the data dir", name)
	}

	login := l.Doc("auth", "status")["name"].(string)
	purge := func() map[string]any {
		doc := l.Doc("auth", "remove", login, "--purge-workspace")
		assert.Equal(t, "workspace_purged", doc["kind"])
		assert.Equal(t, harness.TeamID, doc["team_id"])
		return doc["deleted"].(map[string]any)
	}
	deleted := purge()
	assert.InDelta(t, 1, deleted["login_bindings"], 0, "the daemon bound the login at start")
	assert.InDelta(t, 1, deleted["workspaces"], 0)

	assert.Equal(t, "conversations", l.Doc("conversations", "list", "--limit", "1")["kind"])
	var rebound string
	var workspaces int
	require.NoError(t, openArchive(t, l).QueryRowContext(t.Context(), `SELECT login,
		(SELECT COUNT(*) FROM workspaces WHERE team_id = ?1) FROM login_bindings WHERE team_id = ?1`,
		harness.TeamID).Scan(&rebound, &workspaces))
	assert.Equal(t, login, rebound, "purge rebinds the live login")
	assert.Equal(t, 1, workspaces, "purge restores the workspace binding")
	assert.Equal(t, login, l.Doc("auth", "status")["name"], "purge keeps the login")
}
