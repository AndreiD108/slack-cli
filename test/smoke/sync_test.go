//go:build smoke

package smoke

import (
	"database/sql"
	"encoding/json"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestCrawlHydratesMemberConversations waits for the daemon's crawl of the
// live login to finish, then reads the archive read-only: the general
// channel and every DM have their window stored.
func TestCrawlHydratesMemberConversations(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)

	var status wire.SyncLogin
	require.Eventually(t, func() bool {
		raw, err := json.Marshal(l.Doc("sync", "status", "--login", login))
		require.NoError(t, err)
		var doc wire.SyncStatus
		require.NoError(t, json.Unmarshal(raw, &doc))
		require.Len(t, doc.Logins, 1)
		status = doc.Logins[0]
		return status.State == wire.SyncIdle
	}, 5*time.Minute, 2*time.Second, "sync of %s never went idle", login)
	assert.Equal(t, harness.TeamID, status.TeamID)
	assert.Zero(t, status.Tiers.Window.Remaining)
	assert.Positive(t, status.Tiers.Window.Done)
	assert.Positive(t, status.Messages)
	assert.NotEmpty(t, status.OldestTS)
	assert.Nil(t, status.LastError, "a clean crawl of the smoke workspace")

	dataDir := l.Doc("paths")["data_dir"].(string)
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: filepath.Join(dataDir, store.FileName)}).EscapedPath()+"?mode=ro")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	type covered struct {
		id, kind, state, oldest string
		messages                int
	}
	rows, err := db.QueryContext(t.Context(), `SELECT c.id, c.kind, v.state, COALESCE(v.oldest_ts, ''),
			(SELECT COUNT(*) FROM messages m WHERE m.team_id = c.team_id AND m.conversation_id = c.id)
		FROM conversations c JOIN coverage v ON v.team_id = c.team_id AND v.conversation_id = c.id
		WHERE c.team_id = ? AND (c.kind = 'dm' OR json_extract(c.raw, '$.is_general') = 1)`, harness.TeamID)
	require.NoError(t, err)
	var general, dms []covered
	for rows.Next() {
		var c covered
		require.NoError(t, rows.Scan(&c.id, &c.kind, &c.state, &c.oldest, &c.messages))
		if c.kind == "dm" {
			dms = append(dms, c)
		} else {
			general = append(general, c)
		}
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())

	require.Len(t, general, 1, "the archive holds the general channel")
	assert.Contains(t, []string{"stale", "current"}, general[0].state, "the general channel's window is stored")
	assert.NotEmpty(t, general[0].oldest)
	assert.Positive(t, general[0].messages, "the general channel holds at least its join message")
	require.NotEmpty(t, dms, "the smoke workspace has a DM")
	for _, dm := range dms {
		assert.Contains(t, []string{"stale", "current"}, dm.state, "DM %s", dm.id)
		assert.NotEmpty(t, dm.oldest, "DM %s", dm.id)
	}
}
