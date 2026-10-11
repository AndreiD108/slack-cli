package inbox

import (
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// Start records the requested and effective local-history boundary.
type Start struct {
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
	Position           store.JournalPosition
	StartSequence      int64
	Start              Start
	EventTypes         []store.JournalKind
	CreatedAt          time.Time
	UpdatedAt          time.Time
	LastCollectedAt    *time.Time
	LastAcknowledgedAt *time.Time
	DeliveryMode       string
	DeliveryState      string
	PendingCount       int64
	SelectionRevision  int64
	AckGeneration      string
	Pending            *Batch
	Webhook            *Webhook
}

// ErrInboxNotFound means no subscription has this name in the selected identity.
var ErrInboxNotFound = errors.New("inbox not found")

// Inboxes reads subscriptions and matching queue depths in the caller's snapshot.
func Inboxes(t *store.TeamTx, identity store.JournalIdentity, name string) ([]Inbox, error) {
	if identity.TeamID != t.Team() {
		return nil, store.ErrJournalIdentity
	}
	rows, err := t.SQL().QueryContext(t.Context(), `SELECT i.name, i.generation, i.acknowledged_sequence,
 i.start_sequence, i.start_json, i.event_types, i.created_at, i.updated_at,
 i.last_collected_at, i.last_acknowledged_at, i.delivery_mode, i.delivery_state,
 i.selection_revision, i.ack_generation, i.pending_json, i.webhook_json
 FROM inboxes i WHERE i.team_id = ? AND i.user_id = ? AND i.epoch = ? AND (? = '' OR i.name = ?) ORDER BY i.name`,
		t.Team(), identity.UserID, identity.Epoch, name, name)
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
		var pending, webhook sql.NullString
		v.Position.JournalIdentity = identity
		if err := rows.Scan(&v.Name, &v.Generation, &v.Position.Sequence, &v.StartSequence, &start, &kinds, &created, &updated, &collected, &ack, &v.DeliveryMode, &v.DeliveryState, &v.SelectionRevision, &v.AckGeneration, &pending, &webhook); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(start), &v.Start); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(kinds), &v.EventTypes); err != nil {
			return nil, err
		}
		if pending.Valid {
			if err := json.Unmarshal([]byte(pending.String), &v.Pending); err != nil {
				return nil, err
			}
		}
		if webhook.Valid {
			if err := json.Unmarshal([]byte(webhook.String), &v.Webhook); err != nil {
				return nil, err
			}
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
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	for i := range out {
		after := out[i].Position
		var frozen int64
		if b := out[i].Pending; b != nil {
			after = b.End
			frozen = int64(len(b.Entries))
		}
		out[i].PendingCount, err = t.CountJournal(after, out[i].EventTypes)
		out[i].PendingCount += frozen
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// CreateInbox registers a start already resolved in this transaction.
func CreateInbox(t *store.TeamTx, v Inbox) error {
	if v.Position.TeamID != t.Team() {
		return store.ErrJournalIdentity
	}
	start, err := json.Marshal(v.Start)
	if err != nil {
		return err
	}
	kinds, err := json.Marshal(v.EventTypes)
	if err != nil {
		return err
	}
	_, err = t.SQL().ExecContext(t.Context(), `INSERT INTO inboxes (team_id,user_id,epoch,name,generation,acknowledged_sequence,start_sequence,start_json,event_types,created_at,updated_at)
 VALUES (?,?,?,?,?,?,?,?,?,?,?)`, t.Team(), v.Position.UserID, v.Position.Epoch, v.Name, v.Generation, v.Position.Sequence, v.StartSequence, string(start), string(kinds), t.Now().UnixMilli(), t.Now().UnixMilli())
	return err
}

// ConfigureInbox changes selection without changing progress or the pending generation.
func ConfigureInbox(t *store.TeamTx, v Inbox) error {
	kinds, err := json.Marshal(v.EventTypes)
	if err != nil {
		return err
	}
	result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET event_types = ?, selection_revision = selection_revision + 1, updated_at = ? WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`,
		string(kinds), t.Now().UnixMilli(), t.Team(), v.Position.UserID, v.Name, v.Generation)
	return inboxChanged(result, err)
}

// ResetInbox replaces progress and its generation, fencing previously collected work.
func ResetInbox(t *store.TeamTx, v Inbox, previousGeneration string) error {
	start, err := json.Marshal(v.Start)
	if err != nil {
		return err
	}
	result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET generation = ?, acknowledged_sequence = ?, start_sequence = ?, start_json = ?, updated_at = ?,
 last_collected_at = NULL, last_acknowledged_at = NULL, delivery_state = 'idle', pending_json = NULL
 WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`,
		v.Generation, v.Position.Sequence, v.StartSequence, string(start), t.Now().UnixMilli(), t.Team(), v.Position.UserID, v.Name, previousGeneration)
	if err := inboxChanged(result, err); err != nil {
		return err
	}
	if err := clearReceipts(t, v); err != nil {
		return err
	}
	return resetWebhook(t, v)
}

// DeleteInbox removes only subscription state, fenced against replacement.
func DeleteInbox(t *store.TeamTx, v Inbox) error {
	result, err := t.SQL().ExecContext(t.Context(), `DELETE FROM inboxes WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`, t.Team(), v.Position.UserID, v.Name, v.Generation)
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
