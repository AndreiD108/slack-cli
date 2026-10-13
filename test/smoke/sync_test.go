//go:build smoke

package smoke

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testCrawlHydratesMemberConversations waits for the daemon's crawl of the
// live login to finish, then reads the archive read-only: every history
// segment is done, and the general channel and every DM are hydrated.
func testCrawlHydratesMemberConversations(t *testing.T) {
	l := harness.NewLane(t)
	status := waitSyncIdle(t, l)
	assert.Equal(t, harness.TeamID, status.TeamID)
	require.NotEmpty(t, status.Tiers.Segments)
	recent := status.Tiers.Segments[0]
	assert.Equal(t, int64(7), recent.UntilDays, "the first segment is the latest week")
	assert.Equal(t, int64(9999), status.Tiers.Segments[len(status.Tiers.Segments)-1].UntilDays, "the last segment ends at the floor")
	for _, seg := range status.Tiers.Segments {
		assert.Zero(t, seg.Remaining, "segment %dd", seg.UntilDays)
		assert.Positive(t, seg.Done, "segment %dd", seg.UntilDays)
		assert.Zero(t, seg.ETASeconds, "segment %dd", seg.UntilDays)
	}
	assert.Positive(t, status.Messages)
	assert.NotEmpty(t, status.OldestTS)
	assert.Nil(t, status.LastError, "a clean crawl of the smoke workspace")

	prose := string(l.Run("sync", "status", "--login", status.Login, "--format", "prose").Stdout)
	assert.Contains(t, prose, fmt.Sprintf("%s (%s, %s): idle.\n", status.Login, status.Workspace, status.TeamID))
	assert.Contains(t, prose, fmt.Sprintf("History back 7 days: %d done, 0 remaining.\n", recent.Done))
	assert.Contains(t, prose, "History back to the floor: ")
	assert.Contains(t, prose, fmt.Sprintf("%d messages stored, oldest ", status.Messages))
	assert.Contains(t, l.DaemonLog(), `msg="sync progress"`, "the daemon logged the crawl's progress")
	assert.Nil(t, status.MessagesPerMinute, "no message rate while idle")

	pretty := strings.Split(strings.TrimSuffix(string(l.Run("sync", "status", "--login", status.Login, "--pretty").Stdout), "\n"), "\n")
	var shown []string
	for i, seg := range status.Tiers.Segments {
		if last := i == len(status.Tiers.Segments)-1; last || seg.Done != status.Tiers.Segments[i+1].Done {
			shown = append(shown, fmt.Sprintf("  %-10s%d done", fmt.Sprintf("%dd", seg.UntilDays), seg.Done))
		}
	}
	segs := len(shown)
	require.Len(t, pretty, segs+3, "a header, a row per segment unlike the next, unjoined, and messages (no repair owed): %q", pretty)
	assert.True(t, strings.HasPrefix(pretty[0], status.Login+"  idle, feed "), pretty[0])
	assert.Equal(t, shown, pretty[1:segs+1])
	assert.True(t, strings.HasPrefix(pretty[segs+1], "  unjoined  "), pretty[segs+1])
	assert.True(t, strings.HasPrefix(pretty[segs+2], fmt.Sprintf("  messages  %d (oldest ", status.Messages)), pretty[segs+2])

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
	assert.Contains(t, []string{"stale", "current"}, general[0].state, "the general channel is hydrated")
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
		status = syncLogin(l, login)
		return status.State == wire.SyncIdle
	}, 10*time.Minute, 2*time.Second, "sync of %s never went idle: %+v", login, &status)
	return status
}

// testHistoryDaysRoundTrip checks the history cap settings on the live
// login: the harness logged in with --history-days 9999, sync status shows
// it with its floor, and sync enable --history-days changes both, lowering
// without deleting anything.
func testHistoryDaysRoundTrip(t *testing.T) {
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

// testUnjoinedHistoryDaysRoundTrip sets, zeroes, and clears the unjoined
// override on the live login through sync enable and checks sync status:
// at 0 the unjoined channels are not read and nothing stored is deleted.
func testUnjoinedHistoryDaysRoundTrip(t *testing.T) {
	l := harness.NewLane(t)
	status := waitSyncIdle(t, l)
	login := status.Login
	assert.Nil(t, status.UnjoinedHistoryDays, "the harness login inherits --history-days")
	l.Cleanup("clear unjoined history days", func(ctx context.Context) error {
		_, err := l.Exec(ctx, "sync", "enable", "--login", login, "--clear-unjoined-history-days")
		return err
	})

	set := l.Doc("sync", "enable", "--login", login, "--unjoined-history-days", "30")["login"].(map[string]any)
	assert.InDelta(t, 30, set["unjoined_history_days"], 0)
	assert.InDelta(t, 30, set["effective_unjoined_history_days"], 0)
	thirty := waitSyncIdle(t, l)
	require.NotNil(t, thirty.UnjoinedHistoryDays)
	assert.Equal(t, int64(30), *thirty.UnjoinedHistoryDays)
	assert.Equal(t, status.HistoryFloorTS, thirty.HistoryFloorTS, "member conversations keep their floor")

	zero := l.Doc("sync", "enable", "--login", login, "--unjoined-history-days", "0")["login"].(map[string]any)
	assert.InDelta(t, 0, zero["effective_unjoined_history_days"], 0)
	off := waitSyncIdle(t, l)
	require.NotNil(t, off.UnjoinedHistoryDays)
	assert.Equal(t, int64(0), *off.UnjoinedHistoryDays)
	assert.Equal(t, wire.SyncProgress{}, off.Tiers.Unjoined.History, "no unjoined history is owed at 0")
	assert.GreaterOrEqual(t, off.Messages, status.Messages, "turning unjoined history off deletes nothing")

	cleared := l.Doc("sync", "enable", "--login", login, "--clear-unjoined-history-days")["login"].(map[string]any)
	assert.NotContains(t, cleared, "unjoined_history_days")
	assert.InDelta(t, status.HistoryDays, cleared["effective_unjoined_history_days"], 0, "cleared, unjoined channels follow --history-days")
	assert.Nil(t, waitSyncIdle(t, l).UnjoinedHistoryDays)
}
