package userstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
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
func ReplaceReadMarkers(t *store.TeamTx, markers []ReadMarker, since time.Time) error {
	if err := refreshFence(t, ResourceMarkers, since); err != nil {
		return err
	}
	if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM read_markers WHERE team_id = ?`, t.Team()); err != nil {
		return fmt.Errorf("replace read markers: %w", err)
	}
	for _, m := range markers {
		if err := putMarker(t, m.Conversation, m.ThreadTS, m.LastRead); err != nil {
			return err
		}
	}
	return nil
}

// SetReadMarker stores one marker; threadTS "" is the conversation's own.
func SetReadMarker(t *store.TeamTx, conversation, threadTS, lastRead string) error {
	if err := touch(t, ResourceMarkers); err != nil {
		return err
	}
	return putMarker(t, conversation, threadTS, lastRead)
}

func putMarker(t *store.TeamTx, conversation, threadTS, lastRead string) error {
	if _, err := t.SQL().ExecContext(t.Context(), `INSERT INTO read_markers (team_id, conversation_id, thread_ts, last_read, updated_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (team_id, conversation_id, thread_ts) DO UPDATE SET last_read = excluded.last_read,
			updated_at = excluded.updated_at`,
		t.Team(), conversation, threadTS, lastRead, t.Now().UnixMilli()); err != nil {
		return fmt.Errorf("store read marker %s %s: %w", conversation, threadTS, err)
	}
	return nil
}

// GetReadMarker reads one marker; ok is false when the archive has none.
func GetReadMarker(s *store.Store, ctx context.Context, team, conversation, threadTS string) (m ReadMarker, ok bool, err error) {
	var at int64
	err = s.Reader().QueryRowContext(ctx, `SELECT last_read, updated_at FROM read_markers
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
