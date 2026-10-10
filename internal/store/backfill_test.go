package store

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestBackfillMessageContentResumes migrates an archive with raw rows to
// version 10, interrupts the 0011 backfill after its first batch, and
// finishes it on a second run: every row gets its content, raw and blocks
// go, and no row is rewritten twice.
func TestBackfillMessageContentResumes(t *testing.T) {
	db, err := openDB(filepath.Join(t.TempDir(), "m.db"), 1, "journal_mode(WAL)")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	ctx := t.Context()
	require.NoError(t, migrate(ctx, db, migrations[:10], nil))
	_, err = db.ExecContext(ctx, `INSERT INTO workspaces (team_id, host, updated_at) VALUES ('T1', 'w', 0);
		INSERT INTO conversations (team_id, id, kind, name, updated_at) VALUES ('T1', 'C1', 'channel', 'c', 0)`)
	require.NoError(t, err)
	rows := []struct{ ts, text, blocks, raw string }{
		{
			"1.1", "hi <@U1>", `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"user","user_id":"U1"},{"type":"user","user_id":"U2"}]}]}]`,
			`{"user":"U1","text":"hi <@U1>","client_msg_id":"x"}`,
		},
		{
			"1.2", "", `[{"type":"section","text":{"type":"mrkdwn","text":"Deploy <https://x.test|done>"}}]`,
			`{"bot_id":"B1","username":"deploys","bot_profile":{"name":"Deploy Bot"},"attachments":[{"title":"T","color":"ff0000"}]}`,
		},
		{"1.3", "plain", "", `{"user":"U2","text":"plain"}`},
		{"1.4", "", "", `{"user":"U2","text":"gone"}`},
		{"1.5", "built", "", `{"user":"U3","bot_id":"B2","text":"built"}`},
	}
	for _, r := range rows {
		_, err := db.ExecContext(ctx, `INSERT INTO messages (team_id, conversation_id, ts, user_id, text, blocks, raw, deleted, revision, updated_at)
			VALUES ('T1', 'C1', ?, 'X', ?, ?, ?, ?, 1, 0)`, r.ts, r.text, nullable(r.blocks), r.raw, boolInt(r.ts == "1.4"))
		require.NoError(t, err)
	}
	// 0009 ran on an empty table; the live archive has bot_post from it.
	_, err = db.ExecContext(ctx, "UPDATE messages SET bot_post = 1 WHERE ts = '1.2'")
	require.NoError(t, err)

	backfillBatch = 2
	t.Cleanup(func() { backfillBatch = 2000 })
	b, err := backfillContentBatch(ctx, db, 0)
	require.NoError(t, err)
	assert.Equal(t, 2, b.rows)
	assert.Equal(t, 2, b.reindexed, "folded mention; bot label order changed")
	var progress int64
	require.NoError(t, db.QueryRowContext(ctx, "SELECT last_rowid FROM backfill_progress").Scan(&progress))
	assert.Equal(t, b.last, progress, "the batch and its progress commit together")
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	require.Error(t, migrate(stopped, db, migrations, nil), "a stopped daemon ends the step before the drop")
	var version int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&version))
	assert.Equal(t, 10, version, "the version is recorded only after the whole step")

	var updated int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages WHERE raw = '{}' AND deleted = 0").Scan(&updated))
	assert.Equal(t, 2, updated, "the first batch alone is rewritten")

	require.NoError(t, migrate(ctx, db, migrations, nil))
	require.NoError(t, db.QueryRowContext(ctx, "SELECT MAX(version) FROM schema_migrations").Scan(&version))
	assert.Equal(t, SchemaVersion(), version)
	for _, column := range []string{"raw", "blocks"} {
		var n int
		require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM pragma_table_info('messages') WHERE name = ?", column).Scan(&n))
		assert.Zero(t, n, "%s dropped", column)
	}
	var tables int
	require.NoError(t, db.QueryRowContext(ctx, "SELECT COUNT(*) FROM sqlite_schema WHERE name = 'backfill_progress'").Scan(&tables))
	assert.Zero(t, tables)

	type got struct {
		text, botName string
		attachments   sql.NullString
		botPost       int
		revision      int64
	}
	read := func(ts string) got {
		var g got
		require.NoError(t, db.QueryRowContext(ctx, "SELECT text, bot_name, attachments, bot_post, revision FROM messages WHERE ts = ?", ts).
			Scan(&g.text, &g.botName, &g.attachments, &g.botPost, &g.revision))
		return g
	}
	assert.Equal(t, got{text: "hi <@U1>\n<@U2>", revision: 2}, read("1.1"), "the block-only mention is folded into the text; the index input changed")
	assert.Equal(t, got{
		text: "Deploy <https://x.test|done>", botName: "Deploy Bot", botPost: 1, revision: 2,
		attachments: sql.NullString{String: `[{"kind":"card","title":"T"}]`, Valid: true},
	}, read("1.2"),
		"empty text takes the flattened blocks; profile name before username (the index rendered the username, so it re-chunks); bot_post kept")
	assert.Equal(t, got{text: "plain", revision: 1}, read("1.3"), "unchanged input keeps its revision and chunks")
	assert.Equal(t, got{revision: 1}, read("1.4"), "a tombstone stays empty")
	assert.Equal(t, got{text: "built", revision: 2}, read("1.5"), "the index labelled a nameless bot by its id; bot_name is empty, so it re-chunks")
	queued, err := db.QueryContext(ctx, "SELECT ts, op FROM pending_changes ORDER BY ts")
	require.NoError(t, err)
	defer func() { _ = queued.Close() }()
	var pending []string
	for queued.Next() {
		var ts, op string
		require.NoError(t, queued.Scan(&ts, &op))
		pending = append(pending, ts+" "+op)
	}
	assert.Equal(t, []string{"1.1 edit", "1.2 edit", "1.5 edit"}, pending, "only the rows whose index input changed are re-chunked")
}
