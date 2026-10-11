package inbox

import (
	"crypto/rand"
	"encoding/json"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// SetDeliveryMode changes ownership in the caller's configuration transaction.
// It preserves pending membership and ID but invalidates all old acknowledgements.
func SetDeliveryMode(t *store.TeamTx, captured Inbox, mode string) error {
	if mode != "manual" && mode != "webhook" {
		return usage("unknown delivery mode")
	}
	rows, err := Inboxes(t, captured.Position.JournalIdentity, captured.Name)
	if err != nil {
		return err
	}
	if len(rows) == 0 || rows[0].Generation != captured.Generation || rows[0].AckGeneration != captured.AckGeneration {
		return ErrInboxNotFound
	}
	v := rows[0]
	if v.DeliveryMode == mode {
		return nil
	}
	v.AckGeneration = rand.Text()
	var pending any
	if v.Pending != nil {
		v.Pending.AckCursor = ackCursor(v, v.Pending.ID)
		b, err := json.Marshal(v.Pending)
		if err != nil {
			return err
		}
		pending = string(b)
	}
	result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET delivery_mode = ?, ack_generation = ?, pending_json = ?, updated_at = ?
 WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`,
		mode, v.AckGeneration, pending, t.Now().UnixMilli(), t.Team(), v.Position.UserID, v.Name, v.Generation)
	if err := inboxChanged(result, err); err != nil {
		return err
	}
	return clearReceipts(t, v)
}

func clearReceipts(t *store.TeamTx, v Inbox) error {
	_, err := t.SQL().ExecContext(t.Context(), "DELETE FROM inbox_acknowledgements WHERE team_id = ? AND user_id = ? AND name = ?", t.Team(), v.Position.UserID, v.Name)
	return err
}
