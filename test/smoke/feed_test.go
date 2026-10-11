//go:build smoke

package smoke

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testFeedAppliesEventsAndReconcilesGap waits for the live feed, posts to
// the general channel and sees the message stored from the feed, then drops
// the feed client-side, edits the message while it reconnects, and sees the
// disconnect gap recorded and closed by reconciliation with the edit stored.
func testFeedAppliesEventsAndReconcilesGap(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)

	waitFeedLive(t, l, login)
	general := waitGeneralCurrent(t, l)
	db := openArchive(t, l)
	watchCtx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	stream := subscribeWatch(t, l, watchCtx, general)

	posted, err := l.SlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": general, "text": "smoke feed " + l.RunID.Name("probe")})
	require.NoError(t, err)
	var msg struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(posted, &msg))
	require.NotEmpty(t, msg.TS)
	l.Cleanup("delete feed probe", func(ctx context.Context) error {
		_, err := l.SlackCall(ctx, "chat.delete", map[string]string{"channel": general, "ts": msg.TS})
		return err
	})

	text := func() string {
		var s string
		err := db.QueryRowContext(t.Context(), `SELECT text FROM messages WHERE team_id = ? AND conversation_id = ? AND ts = ?`,
			harness.TeamID, general, msg.TS).Scan(&s)
		if errors.Is(err, sql.ErrNoRows) {
			return ""
		}
		require.NoError(t, err)
		return s
	}
	require.Eventually(t, func() bool { return text() != "" }, time.Minute, time.Second, "posted message never reached the archive")
	assert.Zero(t, openGaps(t, db, general), "the message came from the live feed, with no gap open")

	_, err = l.SlackCall(t.Context(), "reactions.add", map[string]string{"channel": general, "timestamp": msg.TS, "name": "eyes"})
	require.NoError(t, err)
	assertWatchPostAndReaction(t, watchCtx, stream, general, msg.TS)

	dropped := time.Now()
	ok, err := l.DropFeed(t.Context())
	require.NoError(t, err)
	require.True(t, ok, "feed was live")
	_, err = l.SlackCall(t.Context(), "chat.update", map[string]string{"channel": general, "ts": msg.TS, "text": "smoke feed edited"})
	require.NoError(t, err)

	require.Eventually(t, func() bool {
		var opened, closed int
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*), COUNT(closed_at) FROM gaps
			WHERE team_id = ? AND scope = ? AND reason = 'disconnect' AND opened_at >= ?`,
			harness.TeamID, general, dropped.UnixMilli()).Scan(&opened, &closed))
		return opened > 0 && opened == closed
	}, 2*time.Minute, time.Second, "the drop's gap was never recorded and reconciled")
	require.Eventually(t, func() bool { return text() == "smoke feed edited" }, time.Minute, time.Second)

	var state string
	var reconciled int64
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT state, COALESCE(last_reconciled_at, 0) FROM coverage
		WHERE team_id = ? AND conversation_id = ?`, harness.TeamID, general).Scan(&state, &reconciled))
	assert.Equal(t, "current", state)
	assert.GreaterOrEqual(t, reconciled, dropped.UnixMilli())
	assert.Equal(t, wire.FeedLive, waitFeedLive(t, l, login).Feed.State)
	assertJournalKinds(t, l, general, msg.TS, []string{"message_created", "reaction_added", "message_edited"})
}

func openGaps(t *testing.T, db *sql.DB, conversation string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM gaps
		WHERE team_id = ? AND scope = ? AND closed_at IS NULL`, harness.TeamID, conversation).Scan(&n))
	return n
}
