package coverage

import (
	"context"
	"fmt"
	"time"
)

// OpenGap records a known gap before recovery starts. scope names what may
// be missing: a conversation id, or a team-wide scope such as "feed".
func OpenGap(ctx context.Context, db DB, team, scope, reason string, now time.Time) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `INSERT INTO gaps (team_id, scope, reason, opened_at) VALUES (?, ?, ?, ?) RETURNING id`,
		team, scope, reason, now.UnixMilli()).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("open gap: %w", err)
	}
	return id, nil
}

// CloseGap marks a gap recovered. Closing a closed gap keeps its first close time.
func CloseGap(ctx context.Context, db DB, id int64, now time.Time) error {
	if _, err := db.ExecContext(ctx, `UPDATE gaps SET closed_at = ? WHERE id = ? AND closed_at IS NULL`,
		now.UnixMilli(), id); err != nil {
		return fmt.Errorf("close gap: %w", err)
	}
	return nil
}
