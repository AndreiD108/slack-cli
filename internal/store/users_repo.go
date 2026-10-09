package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// User is a workspace member, bot, or deleted account.
type User struct {
	ID          string
	Name        string
	RealName    string
	DisplayName string
	Deleted     bool
	Bot         bool
	Raw         json.RawMessage
}

// UpsertUser stores Slack's view of a user.
func (t *TeamTx) UpsertUser(u User) error {
	if _, err := t.exec(`INSERT INTO users (team_id, id, name, real_name, display_name, deleted, is_bot, raw, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (team_id, id) DO UPDATE SET name = excluded.name, real_name = excluded.real_name,
			display_name = excluded.display_name, deleted = excluded.deleted, is_bot = excluded.is_bot,
			raw = excluded.raw, updated_at = excluded.updated_at`,
		t.team, u.ID, u.Name, u.RealName, u.DisplayName, boolInt(u.Deleted), boolInt(u.Bot), rawJSON(u.Raw),
		t.now.UnixMilli()); err != nil {
		return fmt.Errorf("upsert user %s: %w", u.ID, err)
	}
	return nil
}

// MissingUsers returns message authors with no users row: among the given
// ids, or across the team's messages when among is nil. Bot ids are not
// users and never returned.
func (s *Store) MissingUsers(ctx context.Context, team string, among []string, limit int) ([]string, error) {
	q := `SELECT DISTINCT m.user_id FROM messages m
		WHERE m.team_id = ? AND (m.user_id LIKE 'U%' OR m.user_id LIKE 'W%')
			AND NOT EXISTS (SELECT 1 FROM users u WHERE u.team_id = m.team_id AND u.id = m.user_id)`
	args := []any{team}
	if among != nil {
		if len(among) == 0 {
			return nil, nil
		}
		q += " AND m.user_id IN (?" + strings.Repeat(", ?", len(among)-1) + ")"
		for _, id := range among {
			args = append(args, id)
		}
	}
	rows, err := s.reader.QueryContext(ctx, q+" LIMIT ?", append(args, limit)...)
	if err != nil {
		return nil, fmt.Errorf("read missing users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read missing users: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
