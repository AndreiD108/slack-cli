package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// SetCheckpoint stores a durable sync cursor. conversation "" is team-wide.
func (t *TeamTx) SetCheckpoint(conversation, kind, cursor string) error {
	if _, err := t.exec(`INSERT INTO checkpoints (team_id, conversation_id, kind, cursor, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (team_id, conversation_id, kind) DO UPDATE SET cursor = excluded.cursor, updated_at = excluded.updated_at`,
		t.team, conversation, kind, cursor, t.now.UnixMilli()); err != nil {
		return fmt.Errorf("set checkpoint %s: %w", kind, err)
	}
	return nil
}

// Checkpoint reads a sync cursor inside the transaction; ok is false when
// none was stored.
func (t *TeamTx) Checkpoint(conversation, kind string) (cursor string, ok bool, err error) {
	err = t.queryRow(`SELECT cursor FROM checkpoints WHERE team_id = ? AND conversation_id = ? AND kind = ?`,
		t.team, conversation, kind).Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read checkpoint %s: %w", kind, err)
	}
	return cursor, true, nil
}

// Checkpoint reads a sync cursor; ok is false when none was stored.
func (s *Store) Checkpoint(ctx context.Context, team, conversation, kind string) (cursor string, ok bool, err error) {
	err = s.reader.QueryRowContext(ctx, `SELECT cursor FROM checkpoints
		WHERE team_id = ? AND conversation_id = ? AND kind = ?`, team, conversation, kind).Scan(&cursor)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("read checkpoint %s: %w", kind, err)
	}
	return cursor, true, nil
}

// HistoryCheckpoint is the checkpoint kind of a conversation's history pass.
// A membership flip deletes it, so a pass never resumes under the other
// membership.
const HistoryCheckpoint = "history"

// MembershipCheckpoint is the checkpoint kind holding a conversation's
// membership revision: a counter SetMembership bumps on every flip and
// nothing else writes. Sync work reads it before the conversation and
// commits only while it is unchanged; absent means no flip yet.
const MembershipCheckpoint = "membership"

// RepliesCheckpoint is the checkpoint kind holding the latest_reply a
// thread's replies were last fetched up to.
func RepliesCheckpoint(parentTS string) string { return "replies:" + parentTS }
