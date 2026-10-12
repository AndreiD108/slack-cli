package attempts

import (
	"encoding/json"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// SetAttemptSnapshot pins remotely read content before a reserved attempt writes.
func SetAttemptSnapshot(t *store.Tx, id string, snapshot json.RawMessage) error {
	res, err := t.SQL().ExecContext(t.Context(), `UPDATE attempts SET snapshot=?, updated_at=? WHERE id=? AND state=? AND snapshot IS NULL`, string(snapshot), t.Now().UnixMilli(), id, AttemptReserved)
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
