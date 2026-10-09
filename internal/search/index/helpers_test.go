package index

import (
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

const team = "T1"

type fixture struct {
	t  *testing.T
	st *store.Store
	ix *Indexer
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "acme.slack.com", Login: "a", UserID: "U1", Generation: 1}))
	f := &fixture{t: t, st: st, ix: New(st, slog.New(slog.NewTextHandler(io.Discard, nil)))}
	f.ix.now = func() time.Time { return time.UnixMilli(1_700_000_000_000) }
	f.write(func(tx *store.TeamTx) error {
		for _, u := range []store.User{{ID: "U1", Name: "ana", DisplayName: "Ana"}, {ID: "U2", Name: "bob", RealName: "Robert"}} {
			if err := tx.UpsertUser(u); err != nil {
				return err
			}
		}
		for _, c := range []store.Conversation{
			{ID: "C1", Kind: store.KindChannel, Name: "general", Joined: true},
			{ID: "C2", Kind: store.KindChannel, Name: "random"},
			{ID: "D1", Kind: store.KindDM, DMUserID: "U2", Joined: true},
		} {
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		return nil
	})
	return f
}

func (f *fixture) write(fn func(*store.TeamTx) error) {
	f.t.Helper()
	require.NoError(f.t, f.st.WriteTeam(f.t.Context(), store.Scope{TeamID: team, Generation: 1}, fn))
}

func (f *fixture) drain() {
	f.t.Helper()
	require.NoError(f.t, f.ix.Drain(f.t.Context()))
	require.Zero(f.t, f.count("SELECT COUNT(*) FROM pending_changes"))
}

func (f *fixture) count(q string, args ...any) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.st.Reader().QueryRowContext(f.t.Context(), q, args...).Scan(&n))
	return n
}

func ts(i int) string { return fmt.Sprintf("1700000000.%06d", i) }

// words is message text of about n tokens.
func words(n int) string { return strings.TrimSpace(strings.Repeat(" w", n)) }

func post(conv, at, user, text string) store.Message {
	return store.Message{Conversation: conv, TS: at, User: user, Text: text}
}

func reply(conv, parent, at, user, text string) store.Message {
	return store.Message{Conversation: conv, TS: at, ThreadTS: parent, User: user, Text: text}
}

// add writes messages; a reply also marks its parent as a thread.
func (f *fixture) add(msgs ...store.Message) {
	f.t.Helper()
	f.write(func(tx *store.TeamTx) error {
		for _, m := range msgs {
			if _, err := tx.WriteMessage(m, nil, nil); err != nil {
				return err
			}
			if m.ThreadTS != "" && m.ThreadTS != m.TS {
				if _, err := tx.NoteReply(m.Conversation, m.ThreadTS, m.TS); err != nil {
					return err
				}
			}
		}
		return nil
	})
}

type chunkRow struct {
	ID        int64
	Container string
	Key       string
	Ordinal   int
	Hash      string
	Tier      string
	Text      string
	Members   string // ts:revision, comma-separated
}

func (f *fixture) chunks(conv string) map[string]chunkRow {
	f.t.Helper()
	rows, err := f.st.Reader().QueryContext(f.t.Context(), `SELECT c.id, c.container, c.container_key, c.ordinal,
		c.hash, c.tier, c.text, (SELECT group_concat(m.ts || ':' || m.revision, ',') FROM
			(SELECT ts, revision FROM chunk_messages WHERE chunk_id = c.id ORDER BY ts) m)
		FROM chunks c WHERE c.team_id = ? AND c.conversation_id = ?`, team, conv)
	require.NoError(f.t, err)
	defer func() { _ = rows.Close() }()
	out := map[string]chunkRow{}
	for rows.Next() {
		var r chunkRow
		require.NoError(f.t, rows.Scan(&r.ID, &r.Container, &r.Key, &r.Ordinal, &r.Hash, &r.Tier, &r.Text, &r.Members))
		out[fmt.Sprintf("%s/%s/%d", r.Container, r.Key, r.Ordinal)] = r
	}
	require.NoError(f.t, rows.Err())
	return out
}

type backlogRow struct {
	ChunkID int64
	Hash    string
	Op      string
}

// takeBacklog returns and clears the team's backlog rows, oldest first.
func (f *fixture) takeBacklog() []backlogRow {
	f.t.Helper()
	rows, err := f.st.Reader().QueryContext(f.t.Context(), `SELECT COALESCE(chunk_id, 0), COALESCE(hash, ''), op
		FROM embed_backlog ORDER BY id`)
	require.NoError(f.t, err)
	var out []backlogRow
	for rows.Next() {
		var r backlogRow
		require.NoError(f.t, rows.Scan(&r.ChunkID, &r.Hash, &r.Op))
		out = append(out, r)
	}
	require.NoError(f.t, rows.Err())
	_ = rows.Close()
	require.NoError(f.t, f.st.Write(f.t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), "DELETE FROM embed_backlog")
		return err
	}))
	return out
}

// requireMatchesRebuild checks the incrementally kept chunks against a
// from-scratch rebuild of the conversation; ids must survive it too.
func (f *fixture) requireMatchesRebuild(conv string) {
	f.t.Helper()
	before := f.chunks(conv)
	require.NoError(f.t, f.st.Write(f.t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), `INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at)
			VALUES (?, ?, 'rebuild', 0)`, team, conv)
		return err
	}))
	f.drain()
	after := f.chunks(conv)
	require.Equal(f.t, keys(after), keys(before), "chunk identities after rebuild")
	for k, want := range after {
		require.Equal(f.t, want, before[k], "chunk %s", k)
	}
}

// requireCovered checks every undeleted message is in some chunk and the
// full-text tables hold exactly the chunks of their tier.
func (f *fixture) requireCovered() {
	f.t.Helper()
	require.Zero(f.t, f.count(`SELECT COUNT(*) FROM messages m WHERE m.deleted = 0 AND m.text <> '' AND NOT EXISTS
		(SELECT 1 FROM chunk_messages c WHERE c.team_id = m.team_id AND c.conversation_id = m.conversation_id
		AND c.ts = m.ts)`), "every message with text is chunked")
	for _, tier := range []string{"joined", "unjoined", "monitoring"} {
		table := "chunks_fts_" + tier
		require.Equal(f.t, f.count("SELECT COUNT(*) FROM chunks WHERE tier = ?", tier),
			f.count("SELECT COUNT(*) FROM "+table+"_docsize"), tier)
		require.Zero(f.t, f.count("SELECT COUNT(*) FROM "+table+"_docsize d LEFT JOIN chunks c ON c.id = d.id"+
			" WHERE c.id IS NULL OR c.tier <> ?", tier), tier)
		require.NoError(f.t, f.st.Write(f.t.Context(), func(tx *store.Tx) error {
			_, err := tx.SQL().ExecContext(tx.Context(), "INSERT INTO "+table+" ("+table+") VALUES ('integrity-check')")
			return err
		}), "%s matches its content", table)
	}
}

func keys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}
