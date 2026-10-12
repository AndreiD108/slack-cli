package userstate

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// Section is one sidebar section and the conversations in it.
type Section struct {
	ID          string
	Name        string
	Type        string // standard for the member's own sections; Slack's kinds otherwise
	Emoji       string
	NextID      string // the section after this one; "" for the last
	Truncated   bool   // Slack's first page of channels did not hold them all
	LastUpdated int64
	Channels    []string
}

// HasSection reports whether the team's sidebar holds section id.
func HasSection(t *store.TeamTx, id string) (bool, error) {
	var n int
	if err := t.SQL().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sections WHERE team_id = ? AND id = ?`, t.Team(), id).Scan(&n); err != nil {
		return false, fmt.Errorf("read section: %w", err)
	}
	return n > 0, nil
}

// ReplaceSections makes sections, listed by a refresh that began at since,
// the team's whole sidebar; ErrRefreshRaced when it changed after since. A
// listed section drops its tombstone; tombstones past fenceTTL go.
func ReplaceSections(t *store.TeamTx, sections []Section, since time.Time) error {
	if err := refreshFence(t, ResourceSections, since); err != nil {
		return err
	}
	for _, table := range []string{"sections", "section_channels"} {
		if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM `+table+` WHERE team_id = ?`, t.Team()); err != nil {
			return fmt.Errorf("replace sections: %w", err)
		}
	}
	if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM sections_deleted WHERE team_id = ? AND deleted_at < ?`,
		t.Team(), time.Now().Add(-fenceTTL).UnixMilli()); err != nil {
		return fmt.Errorf("prune section tombstones: %w", err)
	}
	for i := range sections {
		s := &sections[i]
		if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM sections_deleted WHERE team_id = ? AND id = ?`, t.Team(), s.ID); err != nil {
			return fmt.Errorf("clear section tombstone: %w", err)
		}
		if err := putSection(t, *s, false); err != nil {
			return err
		}
		if err := AddSectionChannels(t, s.ID, s.Channels); err != nil {
			return err
		}
	}
	return nil
}

// UpsertSection stores a section's own fields, keeping its channels, unless
// the stored copy was updated later. A new section or a changed NextID moves
// it as Slack does: it is unlinked, then placed before NextID, or last when
// NextID is "".
func UpsertSection(t *store.TeamTx, s Section) error {
	if err := touch(t, ResourceSections); err != nil {
		return err
	}
	var n int
	if err := t.SQL().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM sections_deleted WHERE team_id = ? AND id = ?`, t.Team(), s.ID).Scan(&n); err != nil {
		return fmt.Errorf("read deleted section: %w", err)
	}
	if n > 0 {
		return nil
	}
	var updated int64
	var next string
	err := t.SQL().QueryRowContext(t.Context(), `SELECT last_updated, next_id FROM sections WHERE team_id = ? AND id = ?`, t.Team(), s.ID).
		Scan(&updated, &next)
	exists := true
	switch {
	case errors.Is(err, sql.ErrNoRows):
		exists = false
	case err != nil:
		return fmt.Errorf("read section: %w", err)
	case updated > s.LastUpdated:
		return nil
	}
	if !exists || next != s.NextID {
		if exists {
			if err := relink(t, s.ID, next); err != nil {
				return err
			}
		}
		if err := relink(t, s.NextID, s.ID); err != nil {
			return err
		}
	}
	return putSection(t, s, true)
}

// relink points the section now followed by from (the last one when from
// is "") at to instead; section to itself is never changed.
func relink(t *store.TeamTx, from, to string) error {
	if _, err := t.SQL().ExecContext(t.Context(), `UPDATE sections SET next_id = ? WHERE team_id = ? AND next_id = ? AND id <> ?`,
		to, t.Team(), from, to); err != nil {
		return fmt.Errorf("relink sections: %w", err)
	}
	return nil
}

// putSection writes a section row; keepTruncated leaves a stored row's
// truncated flag, which only a listing knows.
func putSection(t *store.TeamTx, s Section, keepTruncated bool) error {
	truncated := "excluded.truncated"
	if keepTruncated {
		truncated = "truncated"
	}
	if _, err := t.SQL().ExecContext(t.Context(), `INSERT INTO sections (team_id, id, name, type, emoji, next_id, truncated, last_updated)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (team_id, id) DO UPDATE SET name = excluded.name, type = excluded.type, emoji = excluded.emoji,
			next_id = excluded.next_id, truncated = `+truncated+`, last_updated = excluded.last_updated`,
		t.Team(), s.ID, s.Name, s.Type, s.Emoji, s.NextID, boolInt(s.Truncated), s.LastUpdated); err != nil {
		return fmt.Errorf("store section %s: %w", s.ID, err)
	}
	return nil
}

// DeleteSection removes a section and its channel rows; the section before
// it then points past it. Slack never reuses the id, so later events for it
// are ignored until a refresh lists it.
func DeleteSection(t *store.TeamTx, id string) error {
	if err := touch(t, ResourceSections); err != nil {
		return err
	}
	if _, err := t.SQL().ExecContext(t.Context(), `INSERT OR REPLACE INTO sections_deleted (team_id, id, deleted_at) VALUES (?, ?, ?)`,
		t.Team(), id, t.Now().UnixMilli()); err != nil {
		return fmt.Errorf("fence deleted section %s: %w", id, err)
	}
	var next string
	err := t.SQL().QueryRowContext(t.Context(), `SELECT next_id FROM sections WHERE team_id = ? AND id = ?`, t.Team(), id).Scan(&next)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("read section: %w", err)
	}
	for _, q := range []string{
		`DELETE FROM sections WHERE team_id = ? AND id = ?`,
		`DELETE FROM section_channels WHERE team_id = ? AND section_id = ?`,
	} {
		if _, err := t.SQL().ExecContext(t.Context(), q, t.Team(), id); err != nil {
			return fmt.Errorf("delete section %s: %w", id, err)
		}
	}
	return relink(t, id, next)
}

// AddSectionChannels puts conversations in a section. Slack keeps a
// conversation in one section, so they leave any other.
func AddSectionChannels(t *store.TeamTx, section string, conversations []string) error {
	if err := touch(t, ResourceSections); err != nil {
		return err
	}
	for _, c := range conversations {
		if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM section_channels WHERE team_id = ? AND conversation_id = ? AND section_id <> ?`,
			t.Team(), c, section); err != nil {
			return fmt.Errorf("move section channel: %w", err)
		}
		if _, err := t.SQL().ExecContext(t.Context(), `INSERT OR IGNORE INTO section_channels (team_id, section_id, conversation_id) VALUES (?, ?, ?)`,
			t.Team(), section, c); err != nil {
			return fmt.Errorf("add section channel: %w", err)
		}
	}
	return nil
}

// RemoveSectionChannels takes conversations out of a section.
func RemoveSectionChannels(t *store.TeamTx, section string, conversations []string) error {
	if err := touch(t, ResourceSections); err != nil {
		return err
	}
	for _, c := range conversations {
		if _, err := t.SQL().ExecContext(t.Context(), `DELETE FROM section_channels WHERE team_id = ? AND section_id = ? AND conversation_id = ?`,
			t.Team(), section, c); err != nil {
			return fmt.Errorf("remove section channel: %w", err)
		}
	}
	return nil
}

// Sections reads the team's sections in sidebar order (following next
// links from the section nothing points to), each with its conversations.
func Sections(s *store.Store, ctx context.Context, team string) ([]Section, error) {
	rows, err := s.Reader().QueryContext(ctx, `SELECT id, name, type, emoji, next_id, truncated, last_updated
		FROM sections WHERE team_id = ? ORDER BY id`, team)
	if err != nil {
		return nil, fmt.Errorf("read sections: %w", err)
	}
	byID := map[string]*Section{}
	var ids []string
	for rows.Next() {
		var sec Section
		var truncated int
		if err := rows.Scan(&sec.ID, &sec.Name, &sec.Type, &sec.Emoji, &sec.NextID, &truncated, &sec.LastUpdated); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("read sections: %w", err)
		}
		sec.Truncated = truncated != 0
		byID[sec.ID] = &sec
		ids = append(ids, sec.ID)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	members, err := s.Reader().QueryContext(ctx, `SELECT section_id, conversation_id FROM section_channels
		WHERE team_id = ? ORDER BY section_id, conversation_id`, team)
	if err != nil {
		return nil, fmt.Errorf("read section channels: %w", err)
	}
	defer func() { _ = members.Close() }()
	for members.Next() {
		var sid, cid string
		if err := members.Scan(&sid, &cid); err != nil {
			return nil, fmt.Errorf("read section channels: %w", err)
		}
		if sec := byID[sid]; sec != nil {
			sec.Channels = append(sec.Channels, cid)
		}
	}
	if err := members.Err(); err != nil {
		return nil, err
	}
	return sidebarOrder(byID, ids), nil
}

// sidebarOrder walks next links from every head; sections a broken chain
// leaves out follow in id order.
func sidebarOrder(byID map[string]*Section, ids []string) []Section {
	pointed := map[string]bool{}
	for _, sec := range byID {
		pointed[sec.NextID] = true
	}
	out := make([]Section, 0, len(ids))
	placed := map[string]bool{}
	walk := func(id string) {
		for id != "" && !placed[id] && byID[id] != nil {
			placed[id] = true
			out = append(out, *byID[id])
			id = byID[id].NextID
		}
	}
	for _, id := range ids {
		if !pointed[id] {
			walk(id)
		}
	}
	for _, id := range ids {
		walk(id)
	}
	return out
}
