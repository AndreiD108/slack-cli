package coverage

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// Gap reasons.
const (
	ReasonDisconnect     = "disconnect"      // the feed was down: at startup or after a dropped connection
	ReasonUnknownMessage = "unknown_message" // an event named a message the store does not hold
	ReasonApplyFailed    = "apply_failed"    // an event could not be written
)

// KnownGap is an open gap: Scope may miss changes from From onward.
type KnownGap struct {
	ID       int64
	Scope    string
	Reason   string
	From     string
	OpenedAt time.Time
}

// OpenGap records a known gap before recovery starts. scope names what may
// be missing: a conversation id, or a team-wide scope such as "feed". A
// conversation that was current or stale turns gap; the caller marks
// coverage so the scheduler re-plans.
func OpenGap(ctx context.Context, db DB, team, scope, reason, from string, now time.Time) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, `INSERT INTO gaps (team_id, scope, reason, from_ts, opened_at) VALUES (?, ?, ?, ?, ?) RETURNING id`,
		team, scope, reason, nullable(from), now.UnixMilli()).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("open gap: %w", err)
	}
	if err := update(ctx, db, `UPDATE coverage SET state = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ? AND state IN (?, ?)`,
		string(Gap), now.UnixMilli(), team, scope, string(Current), string(Stale)); err != nil {
		return 0, err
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

// OpenGaps lists the team's open gaps by scope, oldest first.
func OpenGaps(ctx context.Context, db Querier, team string) (map[string][]KnownGap, error) {
	rows, err := db.QueryContext(ctx, `SELECT id, scope, reason, COALESCE(from_ts, ''), opened_at
		FROM gaps WHERE team_id = ? AND closed_at IS NULL ORDER BY id`, team)
	if err != nil {
		return nil, fmt.Errorf("read gaps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]KnownGap{}
	for rows.Next() {
		var g KnownGap
		var opened int64
		if err := rows.Scan(&g.ID, &g.Scope, &g.Reason, &g.From, &opened); err != nil {
			return nil, fmt.Errorf("read gaps: %w", err)
		}
		g.OpenedAt = time.UnixMilli(opened)
		out[g.Scope] = append(out[g.Scope], g)
	}
	return out, rows.Err()
}

// GapFence is the newest gap id of the team; 0 when none. A gap opened
// later gets a larger id.
func GapFence(ctx context.Context, db DB, team string) (int64, error) {
	var id int64
	if err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0) FROM gaps WHERE team_id = ?`, team).Scan(&id); err != nil {
		return 0, fmt.Errorf("read gaps: %w", err)
	}
	return id, nil
}

// Reconciled records a completed reconciliation of conversation that proved
// every message up to top and began after the gaps up to id fence were
// opened. It closes those gaps, merges the range of their disconnect gaps
// into gap_before (changes made while the feed was down to messages older
// than the gap's start are not recoverable), and turns a gap or stale
// conversation current once no gap remains open.
func Reconciled(ctx context.Context, db DB, team, conversation, top string, fence int64, now time.Time) error {
	var from sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT MIN(from_ts) FROM gaps
		WHERE team_id = ? AND scope = ? AND closed_at IS NULL AND id <= ? AND reason = ?`,
		team, conversation, fence, ReasonDisconnect).Scan(&from); err != nil {
		return fmt.Errorf("read gaps: %w", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE gaps SET closed_at = ?
		WHERE team_id = ? AND scope = ? AND closed_at IS NULL AND id <= ?`,
		now.UnixMilli(), team, conversation, fence); err != nil {
		return fmt.Errorf("close gaps: %w", err)
	}
	if from.Valid && from.String != "" {
		if err := update(ctx, db, `UPDATE coverage SET
			gap_before_from = CASE WHEN gap_before_from IS NULL OR gap_before_from > ? THEN ? ELSE gap_before_from END,
			gap_before_to = CASE WHEN gap_before_to IS NULL OR gap_before_to < ? THEN ? ELSE gap_before_to END
			WHERE team_id = ? AND conversation_id = ?`,
			from.String, from.String, top, top, team, conversation); err != nil {
			return err
		}
	}
	return update(ctx, db, `UPDATE coverage SET last_reconciled_at = ?, updated_at = ?,
		state = CASE WHEN state IN (?, ?) AND NOT EXISTS (SELECT 1 FROM gaps g
			WHERE g.team_id = coverage.team_id AND g.scope = coverage.conversation_id AND g.closed_at IS NULL)
			THEN ? ELSE state END
		WHERE team_id = ? AND conversation_id = ?`,
		now.UnixMilli(), now.UnixMilli(), string(Gap), string(Stale), string(Current), team, conversation)
}

// GapOpen reports whether scope has an open gap.
func GapOpen(ctx context.Context, db DB, team, scope string) (bool, error) {
	var open bool
	if err := db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM gaps
		WHERE team_id = ? AND scope = ? AND closed_at IS NULL)`, team, scope).Scan(&open); err != nil {
		return false, fmt.Errorf("read gaps: %w", err)
	}
	return open, nil
}
