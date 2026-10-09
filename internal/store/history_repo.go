package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
)

// HistoryFilter pages a conversation's top-level messages, newest first:
// thread parents, plain messages, and replies also sent to the channel.
// Since and Until are inclusive; Before excludes the boundary. Tombstones
// are left out.
type HistoryFilter struct {
	Since  string
	Until  string
	Before string
	Limit  int
}

// History returns one page of a conversation's top-level messages.
func (s *Store) History(ctx context.Context, team, conversation string, f HistoryFilter) ([]Message, error) {
	q := messageListQuery + ` AND (thread_ts IS NULL OR thread_ts = ts OR subtype = 'thread_broadcast')`
	args := []any{team, conversation}
	if f.Since != "" {
		q, args = q+" AND ts >= ?", append(args, f.Since)
	}
	if f.Until != "" {
		q, args = q+" AND ts <= ?", append(args, f.Until)
	}
	if f.Before != "" {
		q, args = q+" AND ts < ?", append(args, f.Before)
	}
	return s.messages(ctx, q+" ORDER BY ts DESC LIMIT ?", append(args, f.Limit)...)
}

// Replies returns one page of a thread's replies after the given ts, oldest
// first, without the parent. Tombstones are left out.
func (s *Store) Replies(ctx context.Context, team, conversation, threadTS, after string, limit int) ([]Message, error) {
	return s.messages(ctx, messageListQuery+` AND thread_ts = ? AND ts != thread_ts AND ts > ? ORDER BY ts LIMIT ?`,
		team, conversation, threadTS, after, limit)
}

// NewestTS returns the ts of the newest stored message of a conversation's
// top level, or of a thread (parent included) when threadTS is set; "" when
// none is stored.
func (s *Store) NewestTS(ctx context.Context, team, conversation, threadTS string) (string, error) {
	q := `SELECT COALESCE(MAX(ts), '') FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0`
	args := []any{team, conversation}
	if threadTS == "" {
		q += ` AND (thread_ts IS NULL OR thread_ts = ts OR subtype = 'thread_broadcast')`
	} else {
		q, args = q+` AND (ts = ? OR thread_ts = ?)`, append(args, threadTS, threadTS)
	}
	var ts string
	if err := s.reader.QueryRowContext(ctx, q, args...).Scan(&ts); err != nil {
		return "", fmt.Errorf("read newest message of %s: %w", conversation, err)
	}
	return ts, nil
}

const messageListQuery = `SELECT ts, COALESCE(thread_ts, ''), COALESCE(user_id, ''), COALESCE(subtype, ''), text,
	blocks, files, COALESCE(edited_ts, ''), deleted, reply_count, COALESCE(latest_reply, ''), raw, revision
	FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0`

func (s *Store) messages(ctx context.Context, q string, args ...any) ([]Message, error) {
	conversation, _ := args[1].(string)
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("read messages of %s: %w", conversation, err)
	}
	defer func() { _ = rows.Close() }()
	var out []Message
	for rows.Next() {
		m := Message{Conversation: conversation}
		var blocks, files sql.NullString
		var deleted int
		var raw string
		if err := rows.Scan(&m.TS, &m.ThreadTS, &m.User, &m.Subtype, &m.Text, &blocks, &files, &m.EditedTS, &deleted,
			&m.ReplyCount, &m.LatestReply, &raw, &m.Revision); err != nil {
			return nil, fmt.Errorf("read messages of %s: %w", conversation, err)
		}
		if blocks.Valid {
			m.Blocks = json.RawMessage(blocks.String)
		}
		if files.Valid {
			m.Files = json.RawMessage(files.String)
		}
		m.Deleted, m.Raw = deleted == 1, json.RawMessage(raw)
		out = append(out, m)
	}
	return out, rows.Err()
}

// Reactions returns the reactions of the given messages by ts, in the order
// they were stored.
func (s *Store) Reactions(ctx context.Context, team, conversation string, ts []string) (map[string][]Reaction, error) {
	out := map[string][]Reaction{}
	if len(ts) == 0 {
		return out, nil
	}
	q, args := inList(`SELECT ts, name, user_id FROM reactions WHERE team_id = ? AND conversation_id = ?`,
		[]any{team, conversation}, "ts", ts)
	rows, err := s.reader.QueryContext(ctx, q+" ORDER BY ts, rowid", args...)
	if err != nil {
		return nil, fmt.Errorf("read reactions of %s: %w", conversation, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t string
		var r Reaction
		if err := rows.Scan(&t, &r.Name, &r.User); err != nil {
			return nil, fmt.Errorf("read reactions of %s: %w", conversation, err)
		}
		out[t] = append(out[t], r)
	}
	return out, rows.Err()
}

// MessageFiles returns the file metadata of the given messages by ts.
func (s *Store) MessageFiles(ctx context.Context, team, conversation string, ts []string) (map[string][]File, error) {
	out := map[string][]File{}
	if len(ts) == 0 {
		return out, nil
	}
	q, args := inList(`SELECT ts, id, name, title, mimetype, size, url_private, permalink FROM files
		WHERE team_id = ? AND conversation_id = ?`, []any{team, conversation}, "ts", ts)
	rows, err := s.reader.QueryContext(ctx, q+" ORDER BY ts, rowid", args...)
	if err != nil {
		return nil, fmt.Errorf("read files of %s: %w", conversation, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var t string
		var f File
		if err := rows.Scan(&t, &f.ID, &f.Name, &f.Title, &f.Mimetype, &f.Size, &f.URLPrivate, &f.Permalink); err != nil {
			return nil, fmt.Errorf("read files of %s: %w", conversation, err)
		}
		out[t] = append(out[t], f)
	}
	return out, rows.Err()
}
