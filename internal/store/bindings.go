package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// Binding ties a team's rows to the one user whose login syncs them.
type Binding struct {
	TeamID     string
	Host       string // workspace host
	TeamName   string
	Login      string
	UserID     string
	Generation uint64 // credential generation; WriteTeam admits only this one
}

// BindingConflictError means the team's rows belong to another user.
type BindingConflictError struct {
	TeamID      string
	BoundUserID string
	BoundLogin  string
	UserID      string
}

func (e *BindingConflictError) Error() string {
	return fmt.Sprintf("team %s holds the archive of user %s (login %q), not user %s",
		e.TeamID, e.BoundUserID, e.BoundLogin, e.UserID)
}

// Bind records the login that syncs a team and its current credential
// generation. The first binding of a team claims it for its user; a later
// login of the same user takes it over. A different user gets a
// *BindingConflictError and nothing changes; only Purge frees the team.
func (s *Store) Bind(ctx context.Context, b Binding) error {
	return s.Write(ctx, func(t *Tx) error {
		var boundUser, boundLogin string
		err := t.queryRow("SELECT user_id, login FROM login_bindings WHERE team_id = ?", b.TeamID).
			Scan(&boundUser, &boundLogin)
		switch {
		case errors.Is(err, sql.ErrNoRows):
		case err != nil:
			return fmt.Errorf("read binding: %w", err)
		case boundUser != b.UserID:
			return &BindingConflictError{TeamID: b.TeamID, BoundUserID: boundUser, BoundLogin: boundLogin, UserID: b.UserID}
		}
		now := t.now.UnixMilli()
		if _, err := t.exec(`INSERT INTO workspaces (team_id, host, name, updated_at) VALUES (?, ?, ?, ?)
			ON CONFLICT (team_id) DO UPDATE SET host = excluded.host, name = excluded.name, updated_at = excluded.updated_at`,
			b.TeamID, b.Host, b.TeamName, now); err != nil {
			return fmt.Errorf("bind workspace: %w", err)
		}
		if _, err := t.exec(`INSERT INTO login_bindings (team_id, login, user_id, generation, bound_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (team_id) DO UPDATE SET login = excluded.login, generation = excluded.generation,
				bound_at = CASE WHEN login_bindings.generation = excluded.generation THEN login_bindings.bound_at
					ELSE excluded.bound_at END`,
			b.TeamID, b.Login, b.UserID, int64(b.Generation), now); err != nil {
			return fmt.Errorf("bind login: %w", err)
		}
		if _, err := t.exec(`INSERT INTO journal_scopes (team_id, user_id, epoch, started_at)
			VALUES (?, ?, lower(hex(randomblob(16))), ?) ON CONFLICT (team_id) DO NOTHING`, b.TeamID, b.UserID, now); err != nil {
			return fmt.Errorf("bind journal: %w", err)
		}
		return nil
	})
}
