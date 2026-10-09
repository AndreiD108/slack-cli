package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// ReadMarker is the login's read position in a conversation (ThreadTS "")
// or one thread: everything at or before LastRead is read.
type ReadMarker struct {
	Conversation string
	ThreadTS     string
	LastRead     string
	UpdatedAt    time.Time // when the archive learned it
}

// ReplaceReadMarkers makes markers, read by a refresh that began at since,
// the team's whole set; ErrRefreshRaced when a marker changed after since.
func (t *TeamTx) ReplaceReadMarkers(markers []ReadMarker, since time.Time) error {
	if err := t.refreshFence(ResourceMarkers, since); err != nil {
		return err
	}
	if _, err := t.exec(`DELETE FROM read_markers WHERE team_id = ?`, t.team); err != nil {
		return fmt.Errorf("replace read markers: %w", err)
	}
	for _, m := range markers {
		if err := t.putMarker(m.Conversation, m.ThreadTS, m.LastRead); err != nil {
			return err
		}
	}
	return nil
}

// SetReadMarker stores one marker; threadTS "" is the conversation's own.
func (t *TeamTx) SetReadMarker(conversation, threadTS, lastRead string) error {
	if err := t.touch(ResourceMarkers); err != nil {
		return err
	}
	return t.putMarker(conversation, threadTS, lastRead)
}

func (t *TeamTx) putMarker(conversation, threadTS, lastRead string) error {
	if _, err := t.exec(`INSERT INTO read_markers (team_id, conversation_id, thread_ts, last_read, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (team_id, conversation_id, thread_ts) DO UPDATE SET last_read = excluded.last_read,
			updated_at = excluded.updated_at`,
		t.team, conversation, threadTS, lastRead, t.now.UnixMilli()); err != nil {
		return fmt.Errorf("store read marker %s %s: %w", conversation, threadTS, err)
	}
	return nil
}

// ReadMarker reads one marker; ok is false when the archive has none.
func (s *Store) ReadMarker(ctx context.Context, team, conversation, threadTS string) (m ReadMarker, ok bool, err error) {
	var at int64
	err = s.reader.QueryRowContext(ctx, `SELECT last_read, updated_at FROM read_markers
		WHERE team_id = ? AND conversation_id = ? AND thread_ts = ?`, team, conversation, threadTS).Scan(&m.LastRead, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return ReadMarker{}, false, nil
	}
	if err != nil {
		return ReadMarker{}, false, fmt.Errorf("read marker: %w", err)
	}
	m.Conversation, m.ThreadTS, m.UpdatedAt = conversation, threadTS, time.UnixMilli(at)
	return m, true, nil
}
