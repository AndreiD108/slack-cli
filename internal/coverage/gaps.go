package coverage

import (
	"context"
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

// Reconciled records a completed reconciliation of conversation that began
// after the gaps up to id fence were opened. It closes those gaps (the
// closed rows stay as the record of the downtime) and turns a gap or stale
// conversation current once no gap remains open.
func Reconciled(ctx context.Context, db DB, team, conversation string, fence int64, now time.Time) error {
	if _, err := db.ExecContext(ctx, `UPDATE gaps SET closed_at = ?
		WHERE team_id = ? AND scope = ? AND closed_at IS NULL AND id <= ?`,
		now.UnixMilli(), team, conversation, fence); err != nil {
		return fmt.Errorf("close gaps: %w", err)
	}
	return update(ctx, db, `UPDATE coverage SET last_reconciled_at = ?, updated_at = ?,
		state = CASE WHEN state IN (?, ?) AND NOT EXISTS (SELECT 1 FROM gaps g
			WHERE g.team_id = coverage.team_id AND g.scope = coverage.conversation_id AND g.closed_at IS NULL)
			THEN ? ELSE state END
		WHERE team_id = ? AND conversation_id = ?`,
		now.UnixMilli(), now.UnixMilli(), string(Gap), string(Stale), string(Current), team, conversation)
}

// Outage is the downtime the closed disconnect gaps not yet repaired
// record: every gap up to Fence (the newest of them) is closed, changes from
// From onward may have been missed, and the repair owed for it covers edits,
// reactions, deletes, and replies the reconciliation could not see.
type Outage struct {
	Fence int64  // newest unrepaired gap id
	From  string // oldest from_ts among them; "" when none named one
	// Seen is the newest from_ts among the gaps opened first: the newest
	// point any conversation was known current before the outage, at or
	// before it began.
	Seen     string
	OpenedAt time.Time // earliest open
	ClosedAt time.Time // latest close
}

// UnrepairedOutage reads the outage owed a repair: the disconnect gaps closed
// with repaired_at null. ok is false when none is.
func UnrepairedOutage(ctx context.Context, db DB, team string) (Outage, bool, error) {
	var o Outage
	var from *string
	var opened, closed *int64
	err := db.QueryRowContext(ctx, `SELECT COALESCE(MAX(id), 0), MIN(from_ts), MIN(opened_at), MAX(closed_at) FROM gaps
		WHERE team_id = ? AND reason = ? AND closed_at IS NOT NULL AND repaired_at IS NULL`,
		team, ReasonDisconnect).Scan(&o.Fence, &from, &opened, &closed)
	if err != nil {
		return o, false, fmt.Errorf("read unrepaired gaps: %w", err)
	}
	if o.Fence == 0 {
		return o, false, nil
	}
	if from != nil {
		o.From = *from
	}
	var seen *string
	if err := db.QueryRowContext(ctx, `SELECT MAX(from_ts) FROM gaps
		WHERE team_id = ? AND reason = ? AND closed_at IS NOT NULL AND repaired_at IS NULL AND opened_at = ?`,
		team, ReasonDisconnect, *opened).Scan(&seen); err != nil {
		return o, false, fmt.Errorf("read unrepaired gaps: %w", err)
	}
	if seen != nil {
		o.Seen = *seen
	}
	o.OpenedAt, o.ClosedAt = time.UnixMilli(*opened), time.UnixMilli(*closed)
	return o, true, nil
}

// UnrepairedFrom maps each conversation with closed disconnect gaps up to
// fence not yet repaired to their newest from_ts, from where its
// reconciliation re-read everything; only conversations with a stored,
// undeleted timeline message from bottom to there are kept.
func UnrepairedFrom(ctx context.Context, db Querier, team string, fence int64, bottom string) (map[string]string, error) {
	rows, err := db.QueryContext(ctx, `SELECT g.scope, g.top FROM (SELECT scope, MAX(from_ts) AS top FROM gaps
			WHERE team_id = ? AND reason = ? AND closed_at IS NOT NULL AND repaired_at IS NULL AND id <= ? AND from_ts IS NOT NULL
			GROUP BY scope) g
		WHERE EXISTS (SELECT 1 FROM messages m WHERE m.team_id = ? AND m.conversation_id = g.scope AND m.deleted = 0
			AND (m.thread_ts IS NULL OR m.thread_ts = m.ts) AND m.ts >= ? AND m.ts <= g.top)`,
		team, ReasonDisconnect, fence, team, bottom)
	if err != nil {
		return nil, fmt.Errorf("read unrepaired gaps: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := map[string]string{}
	for rows.Next() {
		var scope, from string
		if err := rows.Scan(&scope, &from); err != nil {
			return nil, fmt.Errorf("read unrepaired gaps: %w", err)
		}
		out[scope] = from
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read unrepaired gaps: %w", err)
	}
	return out, nil
}

// Repaired records the repair of the closed disconnect gaps up to fence.
func Repaired(ctx context.Context, db DB, team string, fence int64, now time.Time) error {
	if _, err := db.ExecContext(ctx, `UPDATE gaps SET repaired_at = ? WHERE team_id = ? AND reason = ?
		AND closed_at IS NOT NULL AND repaired_at IS NULL AND id <= ?`,
		now.UnixMilli(), team, ReasonDisconnect, fence); err != nil {
		return fmt.Errorf("repair gaps: %w", err)
	}
	return nil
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
