package userstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// Saved item types: a saved message or a reminder.
const (
	SavedMessage  = "message"
	SavedReminder = "reminder"
)

// SavedItem is one entry of the login's Later list. A message item is keyed
// by conversation (ItemID) and TS; a reminder by Slack's id, TS "".
type SavedItem struct {
	ItemType      string
	ItemID        string
	TS            string
	State         string // in_progress, completed, archived
	TodoState     string
	Archived      bool
	Text          string // a reminder's text
	DateCreated   int64
	DateDue       int64 // Unix seconds; 0 none
	DateCompleted int64
	DateUpdated   int64
	Raw           json.RawMessage
}

// SavedKey identifies a saved item.
type SavedKey struct {
	ItemType, ItemID, TS string
}

// Key is the item's identity.
func (s SavedItem) Key() SavedKey { return SavedKey{s.ItemType, s.ItemID, s.TS} }

const savedColumns = `item_type, item_id, ts, state, todo_state, is_archived, text, date_created, date_due,
	date_completed, date_updated, raw`

// fenceTTL bounds how long a deletion fence or tombstone outlives a refresh;
// live events lag seconds, not hours.
const fenceTTL = time.Hour

// ReplaceSaved makes items, listed by a refresh that began at since, the
// team's whole Later list; ErrRefreshRaced when the list changed after
// since. A listed item drops its deletion fence; fences older than
// fenceTTL are pruned.
func ReplaceSaved(t *store.TeamTx, items []SavedItem, since time.Time) error {
	if err := refreshFence(t, ResourceSaved, since); err != nil {
		return err
	}
	if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM saved_items WHERE team_id = ?`, t.Team()); err != nil {
		return fmt.Errorf("replace saved items: %w", err)
	}
	if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM saved_deleted WHERE team_id = ? AND deleted_at < ?`,
		t.Team(), time.Now().Add(-fenceTTL).Unix()); err != nil {
		return fmt.Errorf("prune saved deletion fences: %w", err)
	}
	for i := range items {
		if err := putSaved(t, items[i]); err != nil {
			return err
		}
	}
	return nil
}

// UpsertSaved stores one item unless the stored copy was updated later.
func UpsertSaved(t *store.TeamTx, s SavedItem) error {
	if err := touch(t, ResourceSaved); err != nil {
		return err
	}
	var updated int64
	err := t.SQL().QueryRowContext(t.Context(), `SELECT date_updated FROM saved_items WHERE team_id = ? AND item_type = ? AND item_id = ? AND ts = ?`,
		t.Team(), s.ItemType, s.ItemID, s.TS).Scan(&updated)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("read saved item: %w", err)
	case updated > s.DateUpdated:
		return nil
	}
	err = t.SQL().QueryRowContext(t.Context(), `SELECT date_updated FROM saved_deleted WHERE team_id = ? AND item_type = ? AND item_id = ? AND ts = ?`,
		t.Team(), s.ItemType, s.ItemID, s.TS).Scan(&updated)
	switch {
	case errors.Is(err, sql.ErrNoRows):
	case err != nil:
		return fmt.Errorf("read saved deletion fence: %w", err)
	case updated >= s.DateUpdated:
		return nil
	}
	return putSaved(t, s)
}

func putSaved(t *store.TeamTx, s SavedItem) error {
	if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM saved_deleted WHERE team_id = ? AND item_type = ? AND item_id = ? AND ts = ?`,
		t.Team(), s.ItemType, s.ItemID, s.TS); err != nil {
		return fmt.Errorf("clear saved deletion fence: %w", err)
	}
	if _, err := t.SQL().ExecContext(t.Context(), `INSERT INTO saved_items (team_id, `+savedColumns+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (team_id, item_type, item_id, ts) DO UPDATE SET state = excluded.state,
			todo_state = excluded.todo_state, is_archived = excluded.is_archived, text = excluded.text,
			date_created = excluded.date_created, date_due = excluded.date_due,
			date_completed = excluded.date_completed, date_updated = excluded.date_updated, raw = excluded.raw`,
		t.Team(), s.ItemType, s.ItemID, s.TS, s.State, s.TodoState, boolInt(s.Archived), s.Text, s.DateCreated,
		s.DateDue, s.DateCompleted, s.DateUpdated, rawJSON(s.Raw)); err != nil {
		return fmt.Errorf("store saved item %s %s: %w", s.ItemID, s.TS, err)
	}
	return nil
}

// DeleteSaved removes one item last updated at updated (Unix seconds) and
// fences it: a later event no newer than updated does not restore it. A
// stored row updated after that is kept.
func DeleteSaved(t *store.TeamTx, k SavedKey, updated int64) error {
	if err := touch(t, ResourceSaved); err != nil {
		return err
	}
	if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM saved_items WHERE team_id = ? AND item_type = ? AND item_id = ? AND ts = ?
		AND date_updated <= ?`, t.Team(), k.ItemType, k.ItemID, k.TS, updated); err != nil {
		return fmt.Errorf("delete saved item: %w", err)
	}
	if _, err := t.SQL().ExecContext(t.Context(), `INSERT INTO saved_deleted (team_id, item_type, item_id, ts, date_updated, deleted_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT (team_id, item_type, item_id, ts) DO UPDATE SET
			date_updated = MAX(date_updated, excluded.date_updated), deleted_at = excluded.deleted_at`,
		t.Team(), k.ItemType, k.ItemID, k.TS, updated, time.Now().Unix()); err != nil {
		return fmt.Errorf("fence deleted saved item: %w", err)
	}
	return nil
}

// SavedFilter selects saved items; zero fields do not filter. Rows come
// newest first by creation, then by key, starting after the After* boundary.
type SavedFilter struct {
	Types        []string
	States       []string
	Conversation string // message items of one conversation
	DueOnly      bool   // only items with a due date
	Key          *SavedKey
	AfterCreated int64
	After        *SavedKey
	Limit        int // 0: no limit
}

// SavedItems reads the team's saved items.
func SavedItems(s *store.Store, ctx context.Context, team string, f SavedFilter) ([]SavedItem, error) {
	q := `SELECT ` + savedColumns + ` FROM saved_items WHERE team_id = ?`
	args := []any{team}
	in := func(col string, vals []string) {
		if len(vals) == 0 {
			return
		}
		q += " AND " + col + " IN (?" + strings.Repeat(", ?", len(vals)-1) + ")"
		for _, v := range vals {
			args = append(args, v)
		}
	}
	in("item_type", f.Types)
	in("state", f.States)
	if f.Conversation != "" {
		q += ` AND item_type = 'message' AND item_id = ?`
		args = append(args, f.Conversation)
	}
	if f.DueOnly {
		q += ` AND date_due > 0`
	}
	if k := f.Key; k != nil {
		q += ` AND item_type = ? AND item_id = ? AND ts = ?`
		args = append(args, k.ItemType, k.ItemID, k.TS)
	}
	if a := f.After; a != nil {
		q += ` AND (date_created < ? OR (date_created = ? AND (item_type, item_id, ts) > (?, ?, ?)))`
		args = append(args, f.AfterCreated, f.AfterCreated, a.ItemType, a.ItemID, a.TS)
	}
	q += ` ORDER BY date_created DESC, item_type, item_id, ts`
	if f.Limit > 0 {
		q += ` LIMIT ?`
		args = append(args, f.Limit)
	}
	rows, err := s.Reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("read saved items: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []SavedItem
	for rows.Next() {
		var it SavedItem
		var archived int
		var raw sql.NullString
		if err := rows.Scan(&it.ItemType, &it.ItemID, &it.TS, &it.State, &it.TodoState, &archived, &it.Text,
			&it.DateCreated, &it.DateDue, &it.DateCompleted, &it.DateUpdated, &raw); err != nil {
			return nil, fmt.Errorf("read saved items: %w", err)
		}
		it.Archived = archived != 0
		if raw.Valid {
			it.Raw = json.RawMessage(raw.String)
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

func rawJSON(b json.RawMessage) string {
	if len(b) == 0 {
		return "{}"
	}
	return string(b)
}
