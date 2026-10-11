package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// DraftRefresh describes the last polling attempt and complete snapshot.
type DraftRefresh struct {
	State       string
	StartedAt   time.Time
	ListedAt    time.Time
	CompletedAt time.Time
}

// BeginDraftRefresh marks the listing incomplete until every page commits.
func (t *TeamTx) BeginDraftRefresh(user string, at time.Time) error {
	_, err := t.exec(`INSERT INTO draft_refreshes(team_id,user_id,state,started_at) VALUES(?,?,'refreshing',?)
 ON CONFLICT(team_id,user_id) DO UPDATE SET state='refreshing',started_at=excluded.started_at`, t.team, user, at.UnixNano())
	return err
}

// StaleDrafts records a failed poll or an event requiring a new snapshot.
func (t *TeamTx) StaleDrafts(user string) error {
	_, err := t.exec(`INSERT INTO draft_refreshes(team_id,user_id,state) VALUES(?,?,'stale')
 ON CONFLICT(team_id,user_id) DO UPDATE SET state='stale'`, t.team, user)
	return err
}

// DraftsChanged fences in-flight snapshots after a native draft event.
func (t *TeamTx) DraftsChanged(user string) error {
	if err := t.touch(ResourceDrafts); err != nil {
		return err
	}
	return t.StaleDrafts(user)
}

// DraftRefresh reads polling status without contacting Slack.
func (s *Store) DraftRefresh(ctx context.Context, team, user string) (DraftRefresh, error) {
	var out DraftRefresh
	var started, listed, completed int64
	err := s.reader.QueryRowContext(ctx, `SELECT state,started_at,listed_at,completed_at FROM draft_refreshes WHERE team_id=? AND user_id=?`, team, user).Scan(&out.State, &started, &listed, &completed)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}
	if started != 0 {
		out.StartedAt = time.Unix(0, started)
	}
	if listed != 0 {
		out.ListedAt = time.Unix(0, listed)
	}
	if completed != 0 {
		out.CompletedAt = time.Unix(0, completed)
	}
	return out, err
}
