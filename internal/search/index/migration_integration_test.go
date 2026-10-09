//go:build integration

package index

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/search/chunker"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// rawEra are messages as the archive held them before 0011: text, blocks,
// and the full Slack JSON.
var rawEra = []struct{ ts, text, blocks, raw string }{
	{
		"1700000001.000100", "release notes <https://docs.example.test/r1|r1>", richBlocks,
		`{"user":"U1","text":"release notes <https://docs.example.test/r1|r1>","blocks":` + richBlocks + `,"client_msg_id":"c1","team":"T1"}`,
	},
	{
		"1700000002.000100", "", sectionBlocks,
		`{"bot_id":"B1","bot_profile":{"name":"Deploy Bot"},"text":"","blocks":` + sectionBlocks + `,"attachments":[{"title":"api v2.3",` +
			`"title_link":"https://ci.example.test/42","text":"all green","fields":[{"title":"env","value":"prod"}],"color":"36a64f"},` +
			`{"image_url":"https://ci.example.test/badge.png"}]}`,
	},
	{"1700000003.000100", "plain reply", "", `{"user":"U2","text":"plain reply","thread_ts":"1700000001.000100"}`},
	{"1700000004.000100", "standup at ten", "", `{"user":"U2","text":"standup at ten"}`},
}

const (
	richBlocks = `[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"release notes "},` +
		`{"type":"link","url":"https://docs.example.test/r1","text":"r1"},{"type":"user","user_id":"U2"}]}]}]`
	sectionBlocks = `[{"type":"section","text":{"type":"mrkdwn","text":"Deploy *done* by <@U1>"}}]`
)

// TestMigrationKeepsRecordsAndChunks builds a schema-10 archive with raw
// rows, indexed at the current chunker version with nothing pending, lets
// store.Open run 0011, and checks that the migrated rows render like rows
// written through apply (byte-equal history records), that the index renders
// each message as the raw-era loader did (byte-equal chunk input) except
// where a block-only mention was folded in, and that the migration queued an
// edit for that row alone, so no rebuild follows.
func TestMigrationKeepsRecordsAndChunks(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	seedRawEraArchive(t, ctx, filepath.Join(dir, store.FileName))
	st, err := store.Open(ctx, store.Options{Dir: dir, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	require.NoError(t, err)
	defer func() { _ = st.Close() }()
	require.NoError(t, st.Bind(ctx, store.Binding{TeamID: team, Host: "acme.slack.com", Login: "a", UserID: "U1", Generation: 1}))

	// The raw-era loader rendered the text column (never the blocks), the bot
	// name and attachments from raw. Two rows change index input: the first
	// gains the mention its blocks carried, the second gains its block text
	// (its text column was empty). The migration queues an edit for those two
	// alone; the drain then re-chunks their containers (the thread, the
	// timeline around the bot post), nothing else.
	var pending []string
	queued, err := st.Reader().QueryContext(ctx, "SELECT ts, op FROM pending_changes WHERE team_id = ? ORDER BY ts", team)
	require.NoError(t, err)
	for queued.Next() {
		var ts, op string
		require.NoError(t, queued.Scan(&ts, &op))
		pending = append(pending, ts+" "+op)
	}
	require.NoError(t, queued.Close())
	assert.Equal(t, []string{rawEra[0].ts + " edit", rawEra[1].ts + " edit"}, pending)

	l := &loader{db: st.Reader(), team: team, conv: "C1", names: names{}}
	timeline, err := l.timelineAll(ctx)
	require.NoError(t, err)
	thread, err := l.thread(ctx, "1700000001.000100")
	require.NoError(t, err)
	var after []string
	for _, m := range append(timeline, thread...) {
		after = append(after, m.Text)
	}
	sort.Strings(after)
	assert.Equal(t, []string{
		"@Ana: release notes https://docs.example.test/r1\n@Robert",
		"@Deploy Bot: Deploy *done* by @Ana\napi v2.3\nall green\nenv: prod",
		"@Robert: plain reply",
		"@Robert: standup at ten",
	}, after, "the index renders migrated rows as it rendered raw rows, the two intended changes aside")

	ix := New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	ix.now = func() time.Time { return time.UnixMilli(1_700_000_010_000) }
	require.NoError(t, ix.CheckVersions(ctx))
	require.NoError(t, ix.Drain(ctx))
	var chunkText string
	require.NoError(t, st.Reader().QueryRowContext(ctx, "SELECT COALESCE(group_concat(text, '\n'), '') FROM chunks WHERE team_id = ? AND conversation_id = 'C1'", team).Scan(&chunkText))
	assert.Contains(t, chunkText, "@Ana: release notes https://docs.example.test/r1\n@Robert", "the folded row's thread is re-chunked")
	assert.Contains(t, chunkText, "@Robert: plain reply")
	assert.Contains(t, chunkText, "@Deploy Bot: Deploy *done* by @Ana", "the timeline re-chunks around the changed row")

	// The same Slack JSON written through apply into C2 renders byte-equal
	// records, conversation id aside.
	require.NoError(t, st.WriteTeam(ctx, store.Scope{TeamID: team, Generation: 1}, func(tx *store.TeamTx) error {
		for _, r := range rawEra {
			var m slackapi.Message
			if err := json.Unmarshal([]byte(r.raw), &m); err != nil {
				return err
			}
			m.TS = r.ts
			if _, err := apply.WriteMessage(tx, "C2", &m); err != nil {
				return err
			}
		}
		_, err := tx.NoteReply("C2", rawEra[0].ts, rawEra[2].ts)
		return err
	}))
	rd := &reads.Reader{Store: st}
	scope := reads.Scope{TeamID: team, Workspace: "acme.slack.com"}
	records := func(conv string) string {
		history, err := rd.History(ctx, scope, wire.HistoryQuery{Conversation: conv, Limit: 10, Full: true})
		require.NoError(t, err)
		replies, err := rd.Replies(ctx, scope, wire.RepliesQuery{Conversation: conv, ThreadTS: "1700000001.000100", Limit: 10, Full: true})
		require.NoError(t, err)
		b, err := json.Marshal(append(history.Items, replies.Items...))
		require.NoError(t, err)
		return strings.ReplaceAll(string(b), conv, "C?")
	}
	migrated, live := records("C1"), records("C2")
	assert.Equal(t, live, migrated)
	var items []wire.Message
	require.NoError(t, json.Unmarshal([]byte(migrated), &items))
	require.Len(t, items, 5)
	assert.Equal(t, "Deploy *done* by <@U1>", items[1].Text, "empty text takes the flattened blocks")
	assert.Equal(t, "Deploy Bot", items[1].Author.Name)
	assert.Equal(t, []wire.Attachment{{
		Kind: wire.AttachmentCard, Title: "api v2.3", URL: "https://ci.example.test/42", Text: "all green",
		Fields: []wire.AttachmentField{{Label: "env", Value: "prod"}},
	}}, items[1].Attachments, "the image-only attachment has no summary")
	assert.Equal(t, "release notes <https://docs.example.test/r1|r1>\n<@U2>", items[2].Text, "block-only mention folded in")
	assert.Equal(t, []wire.Mention{{Type: wire.MentionUser, ID: "U2", Name: "Robert"}}, items[2].Mentions)
}

// seedRawEraArchive creates the archive at schema 10 from the migration files
// and inserts rawEra into C1 as an indexed archive holds them: chunker
// version current, nothing pending (the chunks themselves are not seeded; an
// unchanged row's absence from the chunk table after the drain shows it was
// not re-chunked).
func seedRawEraArchive(t *testing.T, ctx context.Context, path string) {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)")
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	files, err := filepath.Glob(filepath.Join("..", "..", "store", "migrations", "*.sql"))
	require.NoError(t, err)
	sort.Strings(files)
	require.GreaterOrEqual(t, len(files), 10)
	_, err = db.ExecContext(ctx, "CREATE TABLE schema_migrations (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at INTEGER NOT NULL) STRICT")
	require.NoError(t, err)
	for i, f := range files[:10] {
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		_, err = db.ExecContext(ctx, string(body))
		require.NoError(t, err, f)
		_, err = db.ExecContext(ctx, "INSERT INTO schema_migrations (version, name, applied_at) VALUES (?, ?, 0)", i+1, filepath.Base(f))
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO workspaces (team_id, host, updated_at) VALUES ('T1', 'acme.slack.com', 0);
		INSERT INTO users (team_id, id, name, display_name, real_name, updated_at) VALUES ('T1', 'U1', 'ana', 'Ana', 'Ana Pop', 0), ('T1', 'U2', 'bob', '', 'Robert', 0);
		INSERT INTO conversations (team_id, id, kind, name, joined, updated_at) VALUES ('T1', 'C1', 'channel', 'general', 1, 0), ('T1', 'C2', 'channel', 'random', 1, 0)`)
	require.NoError(t, err)
	for _, r := range rawEra {
		var m struct {
			User, BotID, ThreadTS string
		}
		require.NoError(t, json.Unmarshal([]byte(r.raw), &struct {
			User     *string `json:"user"`
			BotID    *string `json:"bot_id"`
			ThreadTS *string `json:"thread_ts"`
		}{&m.User, &m.BotID, &m.ThreadTS}))
		user := m.User
		if user == "" {
			user = m.BotID
		}
		var threadTS any
		if m.ThreadTS != "" {
			threadTS = m.ThreadTS
		}
		var blocks any
		if r.blocks != "" {
			blocks = r.blocks
		}
		_, err = db.ExecContext(ctx, `INSERT INTO messages (team_id, conversation_id, ts, thread_ts, user_id, text, blocks, raw, bot_post, revision, updated_at)
			VALUES ('T1', 'C1', ?, ?, ?, ?, ?, ?, ?, 1, 0)`, r.ts, threadTS, user, r.text, blocks, r.raw, boolInt(m.BotID != ""))
		require.NoError(t, err)
	}
	_, err = db.ExecContext(ctx, "INSERT INTO chunker_versions (team_id, version) VALUES ('T1', ?)", chunker.Version)
	require.NoError(t, err)
	_, err = db.ExecContext(ctx, "UPDATE messages SET thread_ts = ts, reply_count = 1, latest_reply = '1700000003.000100' WHERE ts = ?", rawEra[0].ts)
	require.NoError(t, err)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}
