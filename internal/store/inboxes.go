package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// InboxStart records the requested and effective local-history boundary.
type InboxStart struct {
	Mode            string     `json:"mode"`
	RequestedAt     *time.Time `json:"requested_at,omitempty"`
	RequestedCursor string     `json:"requested_cursor,omitempty"`
	EffectiveAt     *time.Time `json:"effective_at,omitempty"`
	Adjustment      string     `json:"adjustment,omitempty"`
}

// Inbox is one identity's durable subscription, independent of journal retention.
type Inbox struct {
	Name               string
	Generation         string
	Position           JournalPosition
	StartSequence      int64
	Start              InboxStart
	EventTypes         []JournalKind
	CreatedAt          time.Time
	UpdatedAt          time.Time
	LastCollectedAt    *time.Time
	LastAcknowledgedAt *time.Time
	DeliveryMode       string
	DeliveryState      string
	PendingCount       int64
}

// ErrInboxNotFound means no subscription has this name in the selected identity.
var ErrInboxNotFound = errors.New("inbox not found")

// Inboxes reads subscriptions and matching queue depths in the caller's snapshot.
func (t *TeamTx) Inboxes(identity JournalIdentity, name string) ([]Inbox, error) {
	if identity.TeamID != t.team {
		return nil, ErrJournalIdentity
	}
	rows, err := t.tx.QueryContext(t.ctx, `SELECT i.name, i.generation, i.acknowledged_sequence,
 i.start_sequence, i.start_json, i.event_types, i.created_at, i.updated_at,
 i.last_collected_at, i.last_acknowledged_at, i.delivery_mode, i.delivery_state,
 (SELECT COUNT(*) FROM change_journal j WHERE j.team_id = i.team_id AND j.user_id = i.user_id
 AND j.sequence > i.acknowledged_sequence AND j.event_type IN (SELECT value FROM json_each(i.event_types)))
 FROM inboxes i WHERE i.team_id = ? AND i.user_id = ? AND i.epoch = ? AND (? = '' OR i.name = ?) ORDER BY i.name`,
		t.team, identity.UserID, identity.Epoch, name, name)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []Inbox{}
	for rows.Next() {
		var v Inbox
		var start, kinds string
		var created, updated int64
		var collected, ack sql.NullInt64
		v.Position.JournalIdentity = identity
		if err := rows.Scan(&v.Name, &v.Generation, &v.Position.Sequence, &v.StartSequence, &start, &kinds, &created, &updated, &collected, &ack, &v.DeliveryMode, &v.DeliveryState, &v.PendingCount); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(start), &v.Start); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(kinds), &v.EventTypes); err != nil {
			return nil, err
		}
		v.CreatedAt, v.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
		if collected.Valid {
			at := time.UnixMilli(collected.Int64)
			v.LastCollectedAt = &at
		}
		if ack.Valid {
			at := time.UnixMilli(ack.Int64)
			v.LastAcknowledgedAt = &at
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// CreateInbox registers a start already resolved in this transaction.
func (t *TeamTx) CreateInbox(v Inbox) error {
	if v.Position.TeamID != t.team {
		return ErrJournalIdentity
	}
	start, err := json.Marshal(v.Start)
	if err != nil {
		return err
	}
	kinds, err := json.Marshal(v.EventTypes)
	if err != nil {
		return err
	}
	_, err = t.exec(`INSERT INTO inboxes (team_id,user_id,epoch,name,generation,acknowledged_sequence,start_sequence,start_json,event_types,created_at,updated_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`, t.team, v.Position.UserID, v.Position.Epoch, v.Name, v.Generation, v.Position.Sequence, v.StartSequence, string(start), string(kinds), t.now.UnixMilli(), t.now.UnixMilli())
	return err
}

// ConfigureInbox changes selection without changing progress or the pending generation.
func (t *TeamTx) ConfigureInbox(v Inbox) error {
	kinds, err := json.Marshal(v.EventTypes)
	if err != nil {
		return err
	}
	result, err := t.exec(`UPDATE inboxes SET event_types = ?, updated_at = ? WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`,
		string(kinds), t.now.UnixMilli(), t.team, v.Position.UserID, v.Name, v.Generation)
	return inboxChanged(result, err)
}

// ResetInbox replaces progress and its generation, fencing previously collected work.
func (t *TeamTx) ResetInbox(v Inbox, previousGeneration string) error {
	start, err := json.Marshal(v.Start)
	if err != nil {
		return err
	}
	result, err := t.exec(`UPDATE inboxes SET generation = ?, acknowledged_sequence = ?, start_sequence = ?, start_json = ?, updated_at = ?,
 last_collected_at = NULL, last_acknowledged_at = NULL, delivery_state = 'idle'
 WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`,
		v.Generation, v.Position.Sequence, v.StartSequence, string(start), t.now.UnixMilli(), t.team, v.Position.UserID, v.Name, previousGeneration)
	return inboxChanged(result, err)
}

// DeleteInbox removes only subscription state, fenced against replacement.
func (t *TeamTx) DeleteInbox(v Inbox) error {
	result, err := t.exec(`DELETE FROM inboxes WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`, t.team, v.Position.UserID, v.Name, v.Generation)
	return inboxChanged(result, err)
}

func inboxChanged(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrInboxNotFound
	}
	return nil
}
