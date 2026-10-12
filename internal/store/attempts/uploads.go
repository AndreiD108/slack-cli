package attempts

import (
	"encoding/json"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// Upload stages describe confirmed progress, not a claim that a failed next
// step had no effect. The attempt's state carries that uncertainty.
const (
	UploadAllocated = "allocated"
	UploadBytesSent = "uploaded"
	UploadCompleted = "completed"
)

// AttemptUpload keeps a private file discoverable even when a later step fails.
type AttemptUpload struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Stage string `json:"stage"`
}

// RecordAttemptUpload records allocation before bytes leave, then each confirmed
// stage. It must succeed before the caller begins another remote step.
func RecordAttemptUpload(t *store.Tx, id string, file AttemptUpload) error {
	var raw string
	var state AttemptState
	if err := t.SQL().QueryRowContext(t.Context(), `SELECT uploads,state FROM attempts WHERE id=?`, id).Scan(&raw, &state); err != nil {
		return err
	}
	if state != AttemptReserved {
		return fmt.Errorf("cannot advance uploads on a non-reserved attempt")
	}
	var files []AttemptUpload
	if err := json.Unmarshal([]byte(raw), &files); err != nil {
		return err
	}
	found := false
	for i, old := range files {
		if old.ID == file.ID {
			files[i] = file
			found = true
			break
		}
	}
	if !found {
		files = append(files, file)
	}
	data, err := json.Marshal(files)
	if err != nil {
		return err
	}
	_, err = t.SQL().ExecContext(t.Context(), `UPDATE attempts SET uploads=?, updated_at=? WHERE id=?`, string(data), t.Now().UnixMilli(), id)
	return err
}
