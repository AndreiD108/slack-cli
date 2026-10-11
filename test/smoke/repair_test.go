//go:build smoke

package smoke

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// testDowntimeRepair posts a parent to a run-id channel and sees it stored,
// stops the run's daemon, replies to that parent with the run's cookie
// while nothing listens, and starts the daemon again. The reconciliation
// after the restart re-reads only what was posted after the stop, so the
// reply is recovered by the repair that follows: it is stored, the restart's
// gaps are marked repaired, and `sync status` owes no repair. The daemon log
// shows which legs Slack served: a refused search or thread view leg is a
// visible lane failure, not a silent fallback.
func testDowntimeRepair(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	waitFeedReconciled(t, l, login)
	db := openArchive(t, l)

	name := l.RunID.Name("repair")
	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": name})
	require.NoError(t, err)
	var channel struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(created, &channel))
	id := channel.Channel.ID
	require.NotEmpty(t, id)
	l.Cleanup("archive channel "+id, func(ctx context.Context) error { return l.ArchiveChannel(ctx, id) })
	word := "rstrt" + string(l.RunID)[strings.LastIndex(string(l.RunID), "-")+1:]
	parentText := "smoke repair parent " + word
	posted, err := l.SlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": id, "text": parentText})
	require.NoError(t, err)
	var parent struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(posted, &parent))
	require.NotEmpty(t, parent.TS)

	stored := func(ts string) (string, int) {
		var text string
		var replies int
		err := db.QueryRowContext(t.Context(), `SELECT text, reply_count FROM messages WHERE team_id = ? AND conversation_id = ? AND ts = ?`,
			harness.TeamID, id, ts).Scan(&text, &replies)
		if errors.Is(err, sql.ErrNoRows) {
			return "", 0
		}
		require.NoError(t, err)
		return text, replies
	}
	require.Eventually(t, func() bool { text, _ := stored(parent.TS); return text != "" }, time.Minute, time.Second, "the parent never reached the archive")

	waitSearchOK(t, l, word)
	stopped := time.Now()
	require.NoError(t, l.StopDaemon(), l.DaemonLog())
	running := false
	t.Cleanup(func() {
		if !running {
			assert.NoError(t, l.StartDaemon(context.Background()))
		}
	})
	replied, err := l.DirectSlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": id, "thread_ts": parent.TS, "text": "smoke repair reply while down"})
	require.NoError(t, err)
	var reply struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(replied, &reply))
	require.NotEmpty(t, reply.TS)
	require.NoError(t, l.StartDaemon(t.Context()))
	running = true
	waitFeedReconciled(t, l, login)

	require.Eventually(t, func() bool { text, _ := stored(reply.TS); return text != "" }, 5*time.Minute, 2*time.Second,
		"the reply posted while the daemon was down was never recovered; daemon log:\n%s", l.DaemonLog())
	text, replies := stored(parent.TS)
	assert.Equal(t, parentText, text)
	assert.Equal(t, 1, replies, "the parent's reply count is raised")

	require.Eventually(t, func() bool {
		var owed int
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM gaps WHERE team_id = ? AND reason = 'disconnect' AND closed_at IS NOT NULL AND repaired_at IS NULL`,
			harness.TeamID).Scan(&owed))
		return owed == 0
	}, 5*time.Minute, 2*time.Second, "the restart's gaps were never marked repaired; daemon log:\n%s", l.DaemonLog())
	var repaired int
	require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM gaps WHERE team_id = ? AND scope = ? AND reason = 'disconnect'
		AND opened_at >= ? AND closed_at IS NOT NULL AND repaired_at IS NOT NULL`, harness.TeamID, id, stopped.UnixMilli()).Scan(&repaired))
	assert.Equal(t, 1, repaired, "the channel's restart gap is closed and repaired")

	status := waitSyncIdle(t, l)
	assert.Nil(t, status.Tiers.Repair, "sync status owes no repair once the pass finished")
	assert.Equal(t, wire.FeedLive, status.Feed.State)

	assertSearchRecovered(t, l, word, id, stopped.Truncate(time.Second))

	log := l.DaemonLog()
	assert.Contains(t, log, "downtime repair finished")
	assert.NotContains(t, log, "downtime repair leg refused by Slack",
		"Slack refused a thread leg for this token: record the code in the handoff before accepting")
}
