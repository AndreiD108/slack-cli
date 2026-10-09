//go:build smoke

package smoke

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestArchiveFileAndPurge checks the daemon's database is private and that
// --purge-workspace frees the team and rebinds the live login. The purge is
// local: it sends nothing to Slack.
func TestArchiveFileAndPurge(t *testing.T) {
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

	// The login still serves through the daemon, and the daemon bound the
	// team again: a second purge finds the new binding.
	var reply wire.SmokeBootstrap
	require.NoError(t, l.Daemon().Do(t.Context(), client.Call{Method: http.MethodGet, Path: wire.PathSmokeBootstrap}, &reply))
	assert.InDelta(t, 1, purge()["login_bindings"], 0)
	assert.Equal(t, login, l.Doc("auth", "status")["name"], "purge keeps the login")
}
