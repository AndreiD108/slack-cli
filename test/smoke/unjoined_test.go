//go:build smoke

package smoke

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// channelState is one conversation's row and coverage as the archive holds
// them, with whether a given message is stored.
type channelState struct {
	joined, rescanned, probe bool
	kind, state, reason      string
	oldest                   string
}

// TestUnjoinedChannelReadAndRejoin answers whether Slack serves the history
// of a public channel the member is not in. With sync off, the lane creates
// a channel, posts a probe message, and leaves; sync then starts with the
// channel already unjoined, so only an unjoined read can store the probe.
// Rejoining then moves the channel back to the joined tier, history kept.
func TestUnjoinedChannelReadAndRejoin(t *testing.T) {
	l := harness.NewLane(t)
	login := l.Doc("auth", "status")["name"].(string)
	l.Doc("sync", "disable", "--login", login)
	l.Cleanup("enable sync", func(ctx context.Context) error {
		_, err := l.Exec(ctx, "sync", "enable", "--login", login)
		return err
	})

	created, err := l.SlackCall(t.Context(), "conversations.create", map[string]string{"name": l.RunID.Name("unjoined")})
	require.NoError(t, err)
	var reply struct {
		Channel struct {
			ID string `json:"id"`
		} `json:"channel"`
	}
	require.NoError(t, json.Unmarshal(created, &reply))
	id := reply.Channel.ID
	require.NotEmpty(t, id)
	l.Cleanup("archive channel "+id, func(ctx context.Context) error {
		if _, err := l.SlackCall(ctx, "conversations.join", map[string]string{"channel": id}); err != nil {
			return err
		}
		_, err := l.SlackCall(ctx, "conversations.archive", map[string]string{"channel": id})
		return err
	})

	posted, err := l.SlackCall(t.Context(), "chat.postMessage", map[string]string{"channel": id, "text": "smoke unjoined probe"})
	require.NoError(t, err)
	var msg struct {
		TS string `json:"ts"`
	}
	require.NoError(t, json.Unmarshal(posted, &msg))
	require.NotEmpty(t, msg.TS)
	_, err = l.SlackCall(t.Context(), "conversations.leave", map[string]string{"channel": id})
	require.NoError(t, err)

	db := openArchive(t, l)
	read := func() channelState {
		var s channelState
		err := db.QueryRowContext(t.Context(), `SELECT c.joined, c.kind, COALESCE(v.state, ''), COALESCE(v.reason, ''),
				COALESCE(v.oldest_ts, ''), v.last_rescan_at IS NOT NULL,
				EXISTS (SELECT 1 FROM messages m WHERE m.team_id = c.team_id AND m.conversation_id = c.id AND m.ts = ?)
			FROM conversations c LEFT JOIN coverage v ON v.team_id = c.team_id AND v.conversation_id = c.id
			WHERE c.team_id = ? AND c.id = ?`, msg.TS, harness.TeamID, id).
			Scan(&s.joined, &s.kind, &s.state, &s.reason, &s.oldest, &s.rescanned, &s.probe)
		if errors.Is(err, sql.ErrNoRows) {
			return channelState{}
		}
		require.NoError(t, err)
		return s
	}

	l.Doc("sync", "enable", "--login", login)
	var left channelState
	require.Eventually(t, func() bool {
		left = read()
		return left.kind != "" && !left.joined && (left.probe || left.state == "partial")
	}, 5*time.Minute, 2*time.Second, "the channel was never read as unjoined: %+v", &left)
	require.NotEqual(t, "not_member", left.reason,
		"Slack refused conversations.history without membership; unjoined channels keep metadata only")
	require.True(t, left.probe, "the unjoined read stored the probe message: %+v", left)
	assert.True(t, left.rescanned, "the unjoined read stamps its rescan time")
	assert.Equal(t, store.TierUnjoined, store.TierOf(store.Kind(left.kind), left.joined))

	_, err = l.SlackCall(t.Context(), "conversations.join", map[string]string{"channel": id})
	require.NoError(t, err)
	restartSync(l, login)
	var joined channelState
	require.Eventually(t, func() bool {
		joined = read()
		return joined.joined && (joined.state == "stale" || joined.state == "current")
	}, 5*time.Minute, 2*time.Second, "the rejoined channel's window never finished: %+v", &joined)
	assert.Equal(t, store.TierJoined, store.TierOf(store.Kind(joined.kind), joined.joined))
	assert.True(t, joined.probe, "message rows stay through the join")
	assert.NotEmpty(t, joined.oldest)
	assert.LessOrEqual(t, joined.oldest, msg.TS, "the unjoined coverage is kept")
	assert.Positive(t, tierChanges(t, db, id), "the join queued a tier change for the search index")
}

// restartSync disables and re-enables the login's sync, so the next crawl
// starts with bootstrap and observes membership now instead of at the
// hourly refresh.
func restartSync(l *harness.Lane, login string) {
	l.T.Helper()
	l.Doc("sync", "disable", "--login", login)
	l.Doc("sync", "enable", "--login", login)
}

func tierChanges(t *testing.T, db *sql.DB, id string) int {
	t.Helper()
	var n int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM pending_changes WHERE team_id = ? AND conversation_id = ? AND op = 'tier'`,
		harness.TeamID, id).Scan(&n))
	return n
}

// openArchive opens the daemon's archive read-only.
func openArchive(t *testing.T, l *harness.Lane) *sql.DB {
	t.Helper()
	dataDir := l.Doc("paths")["data_dir"].(string)
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: filepath.Join(dataDir, store.FileName)}).EscapedPath()+"?mode=ro")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}
