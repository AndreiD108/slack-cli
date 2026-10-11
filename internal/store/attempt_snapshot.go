package store

import (
	"encoding/json"
	"fmt"
)

// SetAttemptSnapshot pins remotely read content before a reserved attempt writes.
func (t *Tx) SetAttemptSnapshot(id string, snapshot json.RawMessage) error {
	res, err := t.exec(`UPDATE attempts SET snapshot=?, updated_at=? WHERE id=? AND state=? AND snapshot IS NULL`, string(snapshot), t.now.UnixMilli(), id, AttemptReserved)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return fmt.Errorf("attempt snapshot requires an unprepared reserved attempt")
	}
	return nil
}
