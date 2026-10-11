package store

import (
	"context"
	"fmt"
	"slices"
)

const topLevel = ` AND (thread_ts IS NULL OR thread_ts = ts OR subtype = 'thread_broadcast')`

// TopLevelTS lists the ts of a conversation's undeleted top-level messages
// (as History selects them) in [since, until], oldest first.
func (s *Store) TopLevelTS(ctx context.Context, team, conversation, since, until string) ([]string, error) {
	return s.tsList(ctx, `SELECT ts FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0`+topLevel+
		` AND ts >= ? AND ts <= ? ORDER BY ts`, team, conversation, since, until)
}

const threadTSQuery = `SELECT ts FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0 AND ts = ?
	UNION SELECT ts FROM messages WHERE team_id = ? AND conversation_id = ? AND deleted = 0 AND thread_ts = ?
	ORDER BY ts`

// ThreadTS lists the ts of a thread's undeleted parent and replies, oldest
// first.
func (s *Store) ThreadTS(ctx context.Context, team, conversation, threadTS string) ([]string, error) {
	return s.tsList(ctx, threadTSQuery, team, conversation, threadTS, team, conversation, threadTS)
}

// MessagesAt returns the undeleted messages among ts, oldest first. The ts
// are bound in batches, so any count stays under SQLite's parameter limit.
func (s *Store) MessagesAt(ctx context.Context, team, conversation string, ts []string) ([]Message, error) {
	var out []Message
	for batch := range slices.Chunk(slices.Sorted(slices.Values(ts)), 500) {
		q, args := inList(messageListQuery, []any{team, conversation}, "ts", batch)
		got, err := s.messages(ctx, q+" ORDER BY ts", args...)
		if err != nil {
			return nil, err
		}
		out = append(out, got...)
	}
	return out, nil
}

func (s *Store) tsList(ctx context.Context, q string, args ...any) ([]string, error) {
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("read message ts of %v: %w", args[1], err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var ts string
		if err := rows.Scan(&ts); err != nil {
			return nil, fmt.Errorf("read message ts of %v: %w", args[1], err)
		}
		out = append(out, ts)
	}
	return out, rows.Err()
}

// ArchiveID is this archive's random id, fixed at creation.
func (s *Store) ArchiveID(ctx context.Context) (string, error) {
	var id string
	if err := s.reader.QueryRowContext(ctx, "SELECT id FROM archive").Scan(&id); err != nil {
		return "", fmt.Errorf("read archive id: %w", err)
	}
	return id, nil
}
