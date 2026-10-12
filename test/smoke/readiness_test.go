//go:build smoke

package smoke

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func waitFeedLive(t *testing.T, l *harness.Lane, login string) wire.SyncLogin {
	t.Helper()
	var st wire.SyncLogin
	require.Eventually(t, func() bool {
		st = syncLogin(l, login)
		return st.Feed.State == wire.FeedLive
	}, 5*time.Minute, 2*time.Second, "feed of %s never went live: %+v", login, &st)
	return st
}

func waitFeedReconciled(t *testing.T, l *harness.Lane, login string) wire.SyncLogin {
	t.Helper()
	var st wire.SyncLogin
	require.Eventually(t, func() bool {
		st = syncLogin(l, login)
		return st.State == wire.SyncIdle && st.Feed.State == wire.FeedLive && st.Feed.Reconciling == 0
	}, 5*time.Minute, 2*time.Second, "feed of %s never reconciled every member conversation: %+v", login, &st)
	return st
}

func waitGeneralCurrent(t *testing.T, l *harness.Lane) string {
	t.Helper()
	db := openArchive(t, l)
	var id string
	require.Eventually(t, func() bool {
		err := db.QueryRowContext(t.Context(), `SELECT c.id FROM conversations c
			JOIN coverage v ON v.team_id = c.team_id AND v.conversation_id = c.id
			WHERE c.team_id = ? AND json_extract(c.raw, '$.is_general') = 1 AND v.state = 'current'
				AND v.history_exhausted = 1`,
			harness.TeamID).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		require.NoError(t, err)
		return true
	}, 5*time.Minute, time.Second, "the general channel never became current")
	return id
}

// waitCurrent waits until conversation is current and its history is
// exhausted, when reads stop carrying its freshness block.
func waitCurrent(t *testing.T, l *harness.Lane, conversation string) {
	t.Helper()
	db := openArchive(t, l)
	require.Eventually(t, func() bool {
		var state string
		var exhausted bool
		err := db.QueryRowContext(t.Context(), `SELECT state, history_exhausted FROM coverage WHERE team_id = ? AND conversation_id = ?`,
			harness.TeamID, conversation).Scan(&state, &exhausted)
		if errors.Is(err, sql.ErrNoRows) {
			return false
		}
		require.NoError(t, err)
		return state == "current" && exhausted
	}, 5*time.Minute, time.Second, "conversation %s never became current", conversation)
}

// Failed status reads leave the zero value so polling keeps waiting.
func syncLogin(l *harness.Lane, login string) wire.SyncLogin {
	res, err := l.Exec(l.T.Context(), "sync", "status", "--login", login)
	if err != nil {
		return wire.SyncLogin{}
	}
	var doc wire.SyncStatus
	if err := json.Unmarshal(res.Stdout, &doc); err != nil || len(doc.Logins) != 1 {
		return wire.SyncLogin{}
	}
	return doc.Logins[0]
}
