package store

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// Message is one message row. Deleted and Revision are store-assigned and
// ignored by UpsertMessage; deletes go through DeleteMessage.
type Message struct {
	Conversation string
	TS           string
	ThreadTS     string // parent ts for replies and for a parent with replies
	User         string // author: user id, or bot id when there is no user
	Subtype      string
	Text         string          // Slack's text, else the flattened blocks, with block-only references folded in (normalize.Text)
	BotName      string          // a bot's display name (normalize.BotName); "" for a member's message
	Attachments  json.RawMessage // JSON array of wire.Attachment summaries; nil when none
	Files        json.RawMessage
	EditedTS     string
	Deleted      bool
	ReplyCount   int
	LatestReply  string
	// BotPost: a bot's message with no quote, link, or app attachment; the
	// messages the monitoring rule counts.
	BotPost  bool
	Revision int64
}

// sameContent reports whether a write of m onto stored changes nothing.
// Slack metadata outside these columns never bumps the revision.
func (m *Message) sameContent(stored *Message) bool {
	return m.ThreadTS == stored.ThreadTS && m.User == stored.User && m.Subtype == stored.Subtype &&
		m.Text == stored.Text && m.BotName == stored.BotName && bytes.Equal(m.Attachments, stored.Attachments) &&
		bytes.Equal(m.Files, stored.Files) && m.EditedTS == stored.EditedTS && m.ReplyCount == stored.ReplyCount &&
		m.LatestReply == stored.LatestReply && m.BotPost == stored.BotPost
}

// UpsertMessage stores Slack's view of a message and reports whether the row
// changed. It is a no-op on an identical replay, on a tombstone, and when m
// carries an older edit than the stored row. A change bumps the revision and
// queues an insert or edit for the search index in the same transaction.
func (t *TeamTx) UpsertMessage(m Message) (bool, error) {
	changed, _, err := t.upsertMessage(m)
	return changed, err
}

// WriteMessage upserts m and replaces its reactions and files, unless the
// stored row is a tombstone or carries a newer edit: then nothing changes,
// so a late replay cannot pair stale reactions with newer content.
func (t *TeamTx) WriteMessage(m Message, reactions []Reaction, files []File) (bool, error) {
	changed, superseded, err := t.upsertMessage(m)
	if err != nil || superseded {
		return false, err
	}
	if err := t.SetReactions(m.Conversation, m.TS, reactions); err != nil {
		return false, err
	}
	return changed, t.SetFiles(m.Conversation, m.TS, files)
}

func (t *TeamTx) upsertMessage(m Message) (changed, superseded bool, err error) {
	stored, err := t.message(m.Conversation, m.TS)
	isNew := errors.Is(err, ErrNotFound)
	if err != nil && !isNew {
		return false, false, err
	}
	op := OpInsert
	if !isNew {
		if stored.Deleted || compareTS(m.EditedTS, stored.EditedTS) < 0 {
			return false, true, nil
		}
		if m.sameContent(&stored) {
			return false, false, nil
		}
		op = OpEdit
	}
	if _, err := t.exec(`INSERT INTO messages (team_id, conversation_id, ts, thread_ts, user_id, subtype, text,
			bot_name, attachments, files, edited_ts, reply_count, latest_reply, bot_post, revision, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?)
		ON CONFLICT (team_id, conversation_id, ts) DO UPDATE SET thread_ts = excluded.thread_ts,
			user_id = excluded.user_id, subtype = excluded.subtype, text = excluded.text, bot_name = excluded.bot_name,
			attachments = excluded.attachments, files = excluded.files, edited_ts = excluded.edited_ts,
			reply_count = excluded.reply_count, latest_reply = excluded.latest_reply, bot_post = excluded.bot_post,
			revision = messages.revision + 1, updated_at = excluded.updated_at`,
		t.team, m.Conversation, m.TS, nullable(m.ThreadTS), nullable(m.User), nullable(m.Subtype), m.Text, m.BotName,
		nullableJSON(m.Attachments), nullableJSON(m.Files), nullable(m.EditedTS), m.ReplyCount, nullable(m.LatestReply),
		boolInt(m.BotPost), t.now.UnixMilli()); err != nil {
		return false, false, fmt.Errorf("upsert message %s/%s: %w", m.Conversation, m.TS, err)
	}
	return true, false, t.enqueue(t.team, m.Conversation, m.ThreadTS, m.TS, op)
}

// DeleteMessage turns a message into a tombstone: deleted set, body, bot
// name, attachments, files, reactions, and file rows cleared, revision
// bumped, delete queued.
// A delete for an unseen message stores a tombstone so a late replay of the
// original cannot resurrect it. Reports whether anything changed.
func (t *TeamTx) DeleteMessage(conversation, ts, threadTS string) (bool, error) {
	stored, err := t.message(conversation, ts)
	switch {
	case errors.Is(err, ErrNotFound):
	case err != nil:
		return false, err
	case stored.Deleted:
		return false, nil
	default:
		threadTS = stored.ThreadTS
	}
	if _, err := t.exec(`INSERT INTO messages (team_id, conversation_id, ts, thread_ts, deleted, revision, updated_at)
		VALUES (?, ?, ?, ?, 1, 1, ?)
		ON CONFLICT (team_id, conversation_id, ts) DO UPDATE SET deleted = 1, text = '', bot_name = '',
			attachments = NULL, files = NULL, bot_post = 0, revision = messages.revision + 1, updated_at = excluded.updated_at`,
		t.team, conversation, ts, nullable(threadTS), t.now.UnixMilli()); err != nil {
		return false, fmt.Errorf("delete message %s/%s: %w", conversation, ts, err)
	}
	for _, table := range []string{"reactions", "files"} {
		if _, err := t.exec("DELETE FROM "+table+" WHERE team_id = ? AND conversation_id = ? AND ts = ?",
			t.team, conversation, ts); err != nil {
			return false, fmt.Errorf("delete message %s/%s: %w", conversation, ts, err)
		}
	}
	return true, t.enqueue(t.team, conversation, threadTS, ts, OpDelete)
}

// Reaction is one member's reaction on a message.
type Reaction struct {
	Name string
	User string
}

// SetReactions replaces a message's reactions. A tombstone keeps none.
func (t *TeamTx) SetReactions(conversation, ts string, reactions []Reaction) error {
	return t.replaceChildren("reactions", conversation, ts, len(reactions), func(i int) (string, []any) {
		return "INSERT INTO reactions (team_id, conversation_id, ts, name, user_id) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING",
			[]any{t.team, conversation, ts, reactions[i].Name, reactions[i].User}
	})
}

// File is the metadata of a file attached to a message; bodies are fetched
// only on explicit download.
type File struct {
	ID         string
	Name       string
	Title      string
	Mimetype   string
	Size       int64
	URLPrivate string
	Permalink  string
}

// SetFiles replaces a message's file metadata. A tombstone keeps none.
func (t *TeamTx) SetFiles(conversation, ts string, files []File) error {
	return t.replaceChildren("files", conversation, ts, len(files), func(i int) (string, []any) {
		f := files[i]
		return `INSERT INTO files (team_id, conversation_id, ts, id, name, title, mimetype, size, url_private, permalink)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			[]any{t.team, conversation, ts, f.ID, f.Name, f.Title, f.Mimetype, f.Size, f.URLPrivate, f.Permalink}
	})
}

func (t *TeamTx) replaceChildren(table, conversation, ts string, n int, row func(int) (string, []any)) error {
	stored, err := t.message(conversation, ts)
	if err != nil {
		return fmt.Errorf("set %s: %w", table, err)
	}
	if _, err := t.exec("DELETE FROM "+table+" WHERE team_id = ? AND conversation_id = ? AND ts = ?",
		t.team, conversation, ts); err != nil {
		return fmt.Errorf("set %s: %w", table, err)
	}
	if stored.Deleted {
		return nil
	}
	for i := range n {
		q, args := row(i)
		if _, err := t.exec(q, args...); err != nil {
			return fmt.Errorf("set %s: %w", table, err)
		}
	}
	return nil
}

func (t *TeamTx) message(conversation, ts string) (Message, error) {
	return scanMessage(t.queryRow(messageQuery, t.team, conversation, ts), conversation, ts)
}

// Message reads one message row, tombstones included.
func (s *Store) Message(ctx context.Context, team, conversation, ts string) (Message, error) {
	return scanMessage(s.reader.QueryRowContext(ctx, messageQuery, team, conversation, ts), conversation, ts)
}

const messageQuery = `SELECT COALESCE(thread_ts, ''), COALESCE(user_id, ''), COALESCE(subtype, ''), text, bot_name,
	attachments, files, COALESCE(edited_ts, ''), deleted, reply_count, COALESCE(latest_reply, ''), bot_post, revision
	FROM messages WHERE team_id = ? AND conversation_id = ? AND ts = ?`

func scanMessage(row *sql.Row, conversation, ts string) (Message, error) {
	m := Message{Conversation: conversation, TS: ts}
	var attachments, files sql.NullString
	var deleted, botPost int
	err := row.Scan(&m.ThreadTS, &m.User, &m.Subtype, &m.Text, &m.BotName, &attachments, &files, &m.EditedTS, &deleted,
		&m.ReplyCount, &m.LatestReply, &botPost, &m.Revision)
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, fmt.Errorf("message %s/%s: %w", conversation, ts, ErrNotFound)
	}
	if err != nil {
		return Message{}, fmt.Errorf("read message %s/%s: %w", conversation, ts, err)
	}
	m.Attachments, m.Files = nullableRaw(attachments), nullableRaw(files)
	m.Deleted, m.BotPost = deleted == 1, botPost == 1
	return m, nil
}

func nullableRaw(v sql.NullString) json.RawMessage {
	if !v.Valid {
		return nil
	}
	return json.RawMessage(v.String)
}

// CompareTS orders Slack timestamps like compareTS.
func CompareTS(a, b string) int { return compareTS(a, b) }

// compareTS orders Slack timestamps ("1712345678.123456") numerically; ""
// sorts first. Malformed values compare as text.
func compareTS(a, b string) int {
	if a == b {
		return 0
	}
	if a == "" {
		return -1
	}
	if b == "" {
		return 1
	}
	ai, af, _ := strings.Cut(a, ".")
	bi, bf, _ := strings.Cut(b, ".")
	if len(ai) != len(bi) {
		if len(ai) < len(bi) {
			return -1
		}
		return 1
	}
	if c := strings.Compare(ai, bi); c != 0 {
		return c
	}
	for len(af) < len(bf) {
		af += "0"
	}
	for len(bf) < len(af) {
		bf += "0"
	}
	return strings.Compare(af, bf)
}

// ThreadTarget is a thread parent whose latest_reply is newer than the
// replies fetched for it.
type ThreadTarget struct {
	TS          string
	LatestReply string
	Fetched     string // latest_reply of the last completed fetch; "" when never
}

// ThreadTargets returns up to limit parents in conversation at or after
// floor ("" for all), newest first, whose replies need a fetch.
func (s *Store) ThreadTargets(ctx context.Context, team, conversation, floor string, limit int) ([]ThreadTarget, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT p.ts, p.latest_reply, COALESCE(k.cursor, '')
		FROM messages p LEFT JOIN checkpoints k ON k.team_id = p.team_id AND k.conversation_id = p.conversation_id
			AND k.kind = 'replies:' || p.ts
		WHERE p.team_id = ? AND p.conversation_id = ? AND p.thread_ts = p.ts AND p.reply_count > 0
			AND p.deleted = 0 AND p.latest_reply > COALESCE(k.cursor, '') AND p.ts >= ?
		ORDER BY p.ts DESC LIMIT ?`, team, conversation, floor, limit)
	if err != nil {
		return nil, fmt.Errorf("read thread targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []ThreadTarget
	for rows.Next() {
		var t ThreadTarget
		if err := rows.Scan(&t.TS, &t.LatestReply, &t.Fetched); err != nil {
			return nil, fmt.Errorf("read thread targets: %w", err)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// ThreadTargetConversations lists the team's conversations holding at least
// one thread target at or after floor ("" for all).
func (s *Store) ThreadTargetConversations(ctx context.Context, team, floor string) (map[string]bool, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT DISTINCT p.conversation_id
		FROM messages p LEFT JOIN checkpoints k ON k.team_id = p.team_id AND k.conversation_id = p.conversation_id
			AND k.kind = 'replies:' || p.ts
		WHERE p.team_id = ? AND p.thread_ts = p.ts AND p.reply_count > 0 AND p.deleted = 0
			AND p.latest_reply > COALESCE(k.cursor, '') AND p.ts >= ?`, team, floor)
	if err != nil {
		return nil, fmt.Errorf("read thread targets: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read thread targets: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// MessageCount counts the team's stored messages, tombstones excluded.
func (s *Store) MessageCount(ctx context.Context, team string) (int64, error) {
	var n int64
	if err := s.reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM messages WHERE team_id = ? AND deleted = 0", team).
		Scan(&n); err != nil {
		return 0, fmt.Errorf("count messages: %w", err)
	}
	return n, nil
}
