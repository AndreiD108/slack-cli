package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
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

// UpsertUser stores Slack's view of a user. A new user or a changed name
// queues a user change: search chunks render names.
func (t *TeamTx) UpsertUser(u User) error {
	var name, realName, displayName string
	err := t.queryRow("SELECT name, real_name, display_name FROM users WHERE team_id = ? AND id = ?", t.team, u.ID).
		Scan(&name, &realName, &displayName)
	renamed := errors.Is(err, sql.ErrNoRows)
	if err != nil && !renamed {
		return fmt.Errorf("read user %s: %w", u.ID, err)
	}
	renamed = renamed || name != u.Name || realName != u.RealName || displayName != u.DisplayName
	if _, err := t.exec(`INSERT INTO users (team_id, id, name, real_name, display_name, deleted, is_bot, raw, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (team_id, id) DO UPDATE SET name = excluded.name, real_name = excluded.real_name,
			display_name = excluded.display_name, deleted = excluded.deleted, is_bot = excluded.is_bot,
			raw = excluded.raw, updated_at = excluded.updated_at`,
		t.team, u.ID, u.Name, u.RealName, u.DisplayName, boolInt(u.Deleted), boolInt(u.Bot), rawJSON(u.Raw),
		t.now.UnixMilli()); err != nil {
		return fmt.Errorf("upsert user %s: %w", u.ID, err)
	}
	if renamed {
		return t.enqueueUser(t.team, u.ID)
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

// UserFilter selects users; zero fields do not filter. Rows come sorted by
// handle, then id, starting after (AfterName, AfterID).
type UserFilter struct {
	IDs          []string
	Handles      []string
	NameContains string // handle, display or real name; case-insensitive for ASCII
	Deleted      *bool
	Bot          *bool
	AfterName    string
	AfterID      string
	Limit        int // 0: no limit
}

// Users lists the team's users that match f.
func (s *Store) Users(ctx context.Context, team string, f UserFilter) ([]User, error) {
	q := `SELECT id, name, real_name, display_name, deleted, is_bot, raw FROM users WHERE team_id = ?`
	args := []any{team}
	q, args = inList(q, args, "id", f.IDs)
	q, args = inList(q, args, "name", f.Handles)
	if f.NameContains != "" {
		q += ` AND (instr(lower(name), lower(?)) > 0 OR instr(lower(display_name), lower(?)) > 0
			OR instr(lower(real_name), lower(?)) > 0)`
		args = append(args, f.NameContains, f.NameContains, f.NameContains)
	}
	if f.Deleted != nil {
		q, args = q+" AND deleted = ?", append(args, boolInt(*f.Deleted))
	}
	if f.Bot != nil {
		q, args = q+" AND is_bot = ?", append(args, boolInt(*f.Bot))
	}
	if f.AfterName != "" || f.AfterID != "" {
		q, args = q+" AND (name > ? OR (name = ? AND id > ?))", append(args, f.AfterName, f.AfterName, f.AfterID)
	}
	q += " ORDER BY name, id"
	if f.Limit > 0 {
		q, args = q+" LIMIT ?", append(args, f.Limit)
	}
	rows, err := s.reader.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("list users: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []User
	for rows.Next() {
		var u User
		var deleted, bot int
		var raw string
		if err := rows.Scan(&u.ID, &u.Name, &u.RealName, &u.DisplayName, &deleted, &bot, &raw); err != nil {
			return nil, fmt.Errorf("list users: %w", err)
		}
		u.Deleted, u.Bot, u.Raw = deleted == 1, bot == 1, json.RawMessage(raw)
		out = append(out, u)
	}
	return out, rows.Err()
}

// User reads one user; ErrNotFound when absent.
func (s *Store) User(ctx context.Context, team, id string) (User, error) {
	users, err := s.Users(ctx, team, UserFilter{IDs: []string{id}})
	if err != nil {
		return User{}, err
	}
	if len(users) == 0 {
		return User{}, fmt.Errorf("user %s: %w", id, ErrNotFound)
	}
	return users[0], nil
}
