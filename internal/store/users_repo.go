package store

import (
	"encoding/json"
	"fmt"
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
