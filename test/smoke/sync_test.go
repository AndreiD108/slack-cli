//go:build smoke

package smoke

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestCrawlHydratesMemberConversations waits for the daemon's crawl of the
// live login to finish, then reads the archive read-only: the general
// channel and every DM have their window stored.
func TestCrawlHydratesMemberConversations(t *testing.T) {
	l := harness.NewLane(t)
	status := waitSyncIdle(t, l)
	assert.Equal(t, harness.TeamID, status.TeamID)
	assert.Zero(t, status.Tiers.Window.Remaining)
	assert.Positive(t, status.Tiers.Window.Done)
	assert.Positive(t, status.Messages)
	assert.NotEmpty(t, status.OldestTS)
	assert.Nil(t, status.LastError, "a clean crawl of the smoke workspace")

	db := openArchive(t, l)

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

// waitSyncIdle waits for the crawl of the lane's login to finish.
func waitSyncIdle(t *testing.T, l *harness.Lane) wire.SyncLogin {
	t.Helper()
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
	return status
}

// TestHistoryDaysRoundTrip checks the history cap settings on the live
// login: the harness logged in with --history-days 9999, sync status shows
// it with its floor, and sync enable --history-days changes both, lowering
// without deleting anything.
func TestHistoryDaysRoundTrip(t *testing.T) {
	l := harness.NewLane(t)
	status := waitSyncIdle(t, l)
	login := status.Login
	assert.Equal(t, int64(9999), status.HistoryDays, "the login's --history-days")
	assert.NotEmpty(t, status.HistoryFloorTS)
	assert.Less(t, status.HistoryFloorTS, status.OldestTS, "the floor is far below the oldest message")
	auth := l.Doc("auth", "status")
	assert.InDelta(t, 9999, auth["history_days"], 0)
	assert.NotEmpty(t, auth["history_floor_at"])
	messages := status.Messages

	l.Cleanup("restore history days", func(ctx context.Context) error {
		_, err := l.Exec(ctx, "sync", "enable", "--login", login, "--history-days", harness.SmokeHistoryDays)
		return err
	})
	doc := l.Doc("sync", "enable", "--login", login, "--history-days", "60")
	assert.InDelta(t, 60, doc["login"].(map[string]any)["history_days"], 0)
	assert.Equal(t, true, doc["daemon"].(map[string]any)["reloaded"])
	lowered := waitSyncIdle(t, l)
	assert.Equal(t, int64(60), lowered.HistoryDays)
	assert.Greater(t, lowered.HistoryFloorTS, status.HistoryFloorTS, "the floor moved up, from the same anchor")
	assert.Equal(t, status.OldestTS, lowered.OldestTS, "stored history keeps its reach")
	assert.GreaterOrEqual(t, lowered.Messages, messages, "lowering deletes nothing")
}
