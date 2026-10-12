package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
)

// HistoryFilter pages a conversation's top-level messages, newest first:
// thread parents, plain messages, and replies also sent to the channel.
// Replies adds every thread reply, selected by its own ts. Since and Until
// are inclusive; Before excludes the boundary. Contains is a literal,
// case-insensitive text filter. Tombstones are left out.
type HistoryFilter struct {
	Since    string
	Until    string
	Before   string
	Contains string
	Limit    int
	Replies  bool
}

// History returns one page of a conversation's top-level messages.
func (s *Store) History(ctx context.Context, team, conversation string, f HistoryFilter) ([]Message, error) {
	q := messageListQuery
	if !f.Replies {
		q += topLevel
	}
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
	q, args = containsClause(q, args, "", f.Contains)
	return s.messages(ctx, q+" ORDER BY ts DESC LIMIT ?", append(args, f.Limit)...)
}

// Replies returns one page of a thread's replies after the given ts, oldest
// first, without the parent. Tombstones are left out.
func (s *Store) Replies(ctx context.Context, team, conversation, threadTS, after string, limit int) ([]Message, error) {
	return s.messages(ctx, messageListQuery+` AND thread_ts = ? AND ts != thread_ts AND ts > ? ORDER BY ts LIMIT ?`,
		team, conversation, threadTS, after, limit)
}

// Around returns the nearest stored messages older and newer than ts, each
// oldest first and at most before and after long: within the thread
// (parent included) when threadTS is set, else within the top level.
// Tombstones are left out.
func (s *Store) Around(ctx context.Context, team, conversation, ts, threadTS string, before, after int) (older, newer []Message, err error) {
	q, args := messageListQuery+topLevel, []any{team, conversation}
	if threadTS != "" {
		q, args = messageListQuery+` AND (ts = ? OR thread_ts = ?)`, append(args, threadTS, threadTS)
	}
	if before > 0 {
		if older, err = s.messages(ctx, q+` AND ts < ? ORDER BY ts DESC LIMIT ?`, append(args, ts, before)...); err != nil {
			return nil, nil, err
		}
		slices.Reverse(older)
	}
	if after > 0 {
		if newer, err = s.messages(ctx, q+` AND ts > ? ORDER BY ts LIMIT ?`, append(args, ts, after)...); err != nil {
			return nil, nil, err
		}
	}
	return older, newer, nil
}

// ArchiveNewestTS returns the ts of the newest stored message of team; ""
// when none is stored.
func (s *Store) ArchiveNewestTS(ctx context.Context, team string) (string, error) {
	var ts string
	if err := s.reader.QueryRowContext(ctx, `SELECT COALESCE(MAX(ts), '') FROM messages WHERE team_id = ? AND deleted = 0`,
		team).Scan(&ts); err != nil {
		return "", fmt.Errorf("read newest message of %s: %w", team, err)
	}
	return ts, nil
}

// NewestTS returns the ts of the newest stored message of a conversation's
// top level, or of a thread (parent included) when threadTS is set; "" when
// none is stored.
func (s *Store) NewestTS(ctx context.Context, team, conversation, threadTS string) (string, error) {
	q := `SELECT COALESCE(MAX(ts), '') FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0`
	args := []any{team, conversation}
	if threadTS == "" {
		q += topLevel
	} else {
		q, args = q+` AND (ts = ? OR thread_ts = ?)`, append(args, threadTS, threadTS)
	}
	var ts string
	if err := s.reader.QueryRowContext(ctx, q, args...).Scan(&ts); err != nil {
		return "", fmt.Errorf("read newest message of %s: %w", conversation, err)
	}
	return ts, nil
}

// StoredReplies counts parent's stored, undeleted replies and returns the
// newest; "" when none.
func (s *Store) StoredReplies(ctx context.Context, team, conversation, parent string) (int, string, error) {
	var count int
	var newest string
	if err := s.reader.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(MAX(ts), '') FROM messages WHERE team_id = ?
		AND conversation_id = ? AND thread_ts = ? AND ts <> thread_ts AND deleted = 0`,
		team, conversation, parent).Scan(&count, &newest); err != nil {
		return 0, "", fmt.Errorf("count replies of %s/%s: %w", conversation, parent, err)
	}
	return count, newest, nil
}

const messageListQuery = `SELECT ts, COALESCE(thread_ts, ''), COALESCE(user_id, ''), COALESCE(subtype, ''), text,
	bot_name, attachments, files, COALESCE(edited_ts, ''), deleted, reply_count, COALESCE(latest_reply, ''), bot_post, revision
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
		var attachments, files sql.NullString
		var deleted, botPost int
		if err := rows.Scan(&m.TS, &m.ThreadTS, &m.User, &m.Subtype, &m.Text, &m.BotName, &attachments, &files,
			&m.EditedTS, &deleted, &m.ReplyCount, &m.LatestReply, &botPost, &m.Revision); err != nil {
			return nil, fmt.Errorf("read messages of %s: %w", conversation, err)
		}
		m.Attachments, m.Files = nullableRaw(attachments), nullableRaw(files)
		m.Deleted, m.BotPost = deleted == 1, botPost == 1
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
