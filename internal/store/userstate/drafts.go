package userstate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// Draft retains native content while present, and revision/observation fences
// after disappearance. ObservedAt is the original read start, never replay time.
type Draft struct {
	ID         string
	UserID     string
	Version    string
	ObservedAt time.Time
	Present    bool
	Deleted    bool
	Sent       bool
	Raw        json.RawMessage
	Files      json.RawMessage
}

const draftColumns = `id, user_id, version, observed_at, present, deleted, sent, data, files`

// UpsertDraft applies an observed revision without reviving newer absences.
func UpsertDraft(t *store.TeamTx, d Draft) error {
	if err := touch(t, ResourceDrafts); err != nil {
		return err
	}
	return putDraft(t, d)
}

func putDraft(t *store.TeamTx, d Draft) error {
	old, err := scanDraft(t.SQL().QueryRowContext(t.Context(), `SELECT `+draftColumns+` FROM drafts WHERE team_id=? AND user_id=? AND id=?`, t.Team(), d.UserID, d.ID))
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if errors.Is(err, sql.ErrNoRows) {
		// A complete snapshot also fences IDs that failed to reach the archive.
		var listed int64
		boundErr := t.SQL().QueryRowContext(t.Context(), `SELECT listed_at FROM draft_refreshes WHERE team_id=? AND user_id=?`, t.Team(), d.UserID).Scan(&listed)
		if boundErr != nil && !errors.Is(boundErr, sql.ErrNoRows) {
			return boundErr
		}
		if boundErr == nil && listed > 0 && d.ObservedAt.UnixNano() <= listed {
			return nil
		}
	}
	if err == nil && (d.ObservedAt.Before(old.ObservedAt) || store.CompareTS(d.Version, old.Version) < 0 || ((old.Deleted || old.Sent) && !d.Deleted && !d.Sent)) {
		return nil
	}
	if !d.Present || d.Deleted || d.Sent {
		d.Raw = nil
		d.Files = nil
	}
	_, err = t.SQL().ExecContext(t.Context(), `INSERT INTO drafts (team_id, `+draftColumns+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
 ON CONFLICT(team_id,user_id,id) DO UPDATE SET version=excluded.version, observed_at=excluded.observed_at,
 present=excluded.present, deleted=excluded.deleted, sent=excluded.sent, data=excluded.data, files=excluded.files`,
		t.Team(), d.ID, d.UserID, d.Version, d.ObservedAt.UnixNano(), boolInt(d.Present), boolInt(d.Deleted), boolInt(d.Sent), string(d.Raw), string(d.Files))
	if err != nil {
		return fmt.Errorf("store draft: %w", err)
	}
	return nil
}

// ReplaceDrafts commits only a complete listing. Absent IDs retain a fence but
// no content, so a delayed local application cannot resurrect their old text.
func ReplaceDrafts(t *store.TeamTx, user string, drafts []Draft, since time.Time) error {
	if err := refreshFence(t, ResourceDrafts, since); err != nil {
		return err
	}
	missing := `UPDATE drafts SET present=0, data='', files='', observed_at=? WHERE team_id=? AND user_id=? AND observed_at<=?`
	args := []any{since.UnixNano(), t.Team(), user, since.UnixNano()}
	for i, d := range drafts {
		if d.UserID != user {
			return fmt.Errorf("draft listing has another owner")
		}
		d.Present = true
		d.ObservedAt = since
		if err := putDraft(t, d); err != nil {
			return err
		}
		if i == 0 {
			missing += ` AND id NOT IN (?`
		} else {
			missing += `,?`
		}
		args = append(args, d.ID)
	}
	if len(drafts) > 0 {
		missing += `)`
	}
	if _, err := t.SQL().ExecContext(t.Context(), missing, args...); err != nil {
		return err
	}
	_, err := t.SQL().ExecContext(t.Context(), `INSERT INTO draft_refreshes(team_id,user_id,state,started_at,listed_at,completed_at) VALUES(?,?,'current',?,?,?)
 ON CONFLICT(team_id,user_id) DO UPDATE SET state='current',started_at=excluded.started_at,listed_at=excluded.listed_at,completed_at=excluded.completed_at`, t.Team(), user, since.UnixNano(), since.UnixNano(), t.Now().UnixNano())
	return err
}

// GetDraft reads one record, including an absence or terminal fence.
func GetDraft(s *store.Store, ctx context.Context, team, user, id string) (Draft, error) {
	d, err := scanDraft(s.Reader().QueryRowContext(ctx, `SELECT `+draftColumns+` FROM drafts WHERE team_id=? AND user_id=? AND id=?`, team, user, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, store.ErrNotFound
	}
	return d, err
}

// Drafts lists active drafts, newest revision first and ID as the tie-breaker.
func Drafts(s *store.Store, ctx context.Context, team, user, afterVersion, afterID string, limit int) ([]Draft, error) {
	q := `SELECT ` + draftColumns + ` FROM drafts WHERE team_id=? AND user_id=? AND present=1 AND deleted=0 AND sent=0`
	args := []any{team, user}
	if afterID != "" {
		q += ` AND (version < ? OR (version = ? AND id > ?))`
		args = append(args, afterVersion, afterVersion, afterID)
	}
	q += ` ORDER BY version DESC,id LIMIT ?`
	args = append(args, limit)
	rows, err := s.Reader().QueryContext(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Draft{}
	for rows.Next() {
		d, err := scanDraft(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func scanDraft(row interface{ Scan(...any) error }) (Draft, error) {
	var d Draft
	var observed int64
	var present, deleted, sent int
	var raw, files string
	err := row.Scan(&d.ID, &d.UserID, &d.Version, &observed, &present, &deleted, &sent, &raw, &files)
	d.ObservedAt = time.Unix(0, observed)
	d.Present = present != 0
	d.Deleted = deleted != 0
	d.Sent = sent != 0
	d.Raw = json.RawMessage(raw)
	d.Files = json.RawMessage(files)
	return d, err
}
