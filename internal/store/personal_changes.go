package store

import (
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// Organization resources whose refresh replaces the stored copy whole.
const (
	ResourceSaved    = "saved"
	ResourceMarkers  = "read_markers"
	ResourceSections = "sections"
	ResourceDrafts   = "drafts"
)

// ErrRefreshRaced refuses a refresh commit: an event or write changed the
// resource after the refresh began reading Slack. Restart the refresh.
var ErrRefreshRaced = errors.New("the resource changed while the refresh read Slack")

// touch records a change to resource at the transaction's time.
func (t *TeamTx) touch(resource string) error {
	if _, err := t.exec(`INSERT INTO personal_changes (team_id, resource, changed_at) VALUES (?, ?, ?)
		ON CONFLICT (team_id, resource) DO UPDATE SET changed_at = MAX(changed_at, excluded.changed_at)`,
		t.team, resource, t.now.UnixMilli()); err != nil {
		return fmt.Errorf("note %s change: %w", resource, err)
	}
	return nil
}

// refreshFence returns ErrRefreshRaced when resource changed at or after
// since, the start of the refresh about to replace it.
func (t *TeamTx) refreshFence(resource string, since time.Time) error {
	var at int64
	err := t.queryRow(`SELECT changed_at FROM personal_changes WHERE team_id = ? AND resource = ?`, t.team, resource).Scan(&at)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return nil
	case err != nil:
		return fmt.Errorf("read %s change time: %w", resource, err)
	case at >= since.UnixMilli():
		return ErrRefreshRaced
	}
	return nil
}
