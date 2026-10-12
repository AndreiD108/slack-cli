//go:build smoke

package smoke

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testAgePurge lowers the member floor to 60 days and the unjoined override
// to 0, purges with consent, and checks the archive: no unjoined public
// channel message is left, and no member message older than the floor is
// left unless its thread has a message or latest reply at or after it.
func testAgePurge(t *testing.T) {
	l := harness.NewLane(t)
	status := waitSyncIdle(t, l)
	login, team := status.Login, status.TeamID
	db := openArchive(t, l)
	count := func(query string, args ...any) int64 {
		var n int64
		require.NoError(t, db.QueryRowContext(t.Context(), query, args...).Scan(&n))
		return n
	}
	unjoined := func() int64 {
		return count(`SELECT COUNT(*) FROM messages m JOIN conversations c ON c.team_id = m.team_id AND c.id = m.conversation_id
			WHERE m.team_id = ? AND c.kind = 'channel' AND c.joined = 0`, team)
	}
	before := unjoined()
	l.Cleanup("restore history settings", func(ctx context.Context) error {
		_, err := l.Exec(ctx, "sync", "enable", "--login", login, "--history-days", harness.SmokeHistoryDays, "--clear-unjoined-history-days")
		return err
	})

	doc := l.Mutate("sync", "enable", "--login", login, "--history-days", "60", "--unjoined-history-days", "0", "--purge")
	purge := doc["purge"].(map[string]any)
	if purge["state"] == wire.PurgeRunning {
		var result *wire.SyncPurge
		require.Eventually(t, func() bool {
			result = syncLogin(l, login).Purge
			return result != nil && result.State == wire.PurgeDone
		}, 10*time.Minute, 2*time.Second, "the purge result never reached sync status")
		require.Nil(t, result.Error)
		purge = map[string]any{"messages_deleted": float64(result.MessagesDeleted)}
	}
	assert.GreaterOrEqual(t, purge["messages_deleted"].(float64), float64(before), "every unjoined message is counted")

	after := waitSyncIdle(t, l)
	assert.Zero(t, unjoined(), "unjoined override 0 empties unjoined channels")
	floor := after.HistoryFloorTS
	require.NotEmpty(t, floor)
	assert.Zero(t, count(`SELECT COUNT(*) FROM messages m WHERE m.team_id = ? AND m.ts < ? AND NOT EXISTS (
		SELECT 1 FROM messages k WHERE k.team_id = m.team_id AND k.conversation_id = m.conversation_id
		AND COALESCE(NULLIF(k.thread_ts, ''), k.ts) = COALESCE(NULLIF(m.thread_ts, ''), m.ts)
		AND (k.ts >= ? OR COALESCE(k.latest_reply, '') >= ?))`, team, floor, floor, floor),
		"no member message below the floor outside a thread kept whole")

	again := l.Mutate("sync", "enable", "--login", login, "--purge")["purge"].(map[string]any)
	if again["state"] == wire.PurgeDone {
		assert.InDelta(t, 0, again["messages_deleted"], 0, "unchanged settings delete nothing more")
	}
}
