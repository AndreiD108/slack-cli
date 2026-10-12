package coverage

import (
	"context"
	"fmt"
	"time"
)

// ReasonPlanLimit marks history Slack may hide because of the workspace's
// plan: the conversation predates the plan's visible window.
const ReasonPlanLimit = "plan_limit"

// BeginPass restarts coverage for a history pass that walks back from
// newest: nothing older is claimed until the pass reaches it.
func BeginPass(ctx context.Context, db DB, team, conversation, newest string, now time.Time) error {
	return update(ctx, db, `UPDATE coverage SET newest_ts = ?, oldest_ts = NULL, history_exhausted = 0, history_capped = 0,
		updated_at = ? WHERE team_id = ? AND conversation_id = ?`, newest, now.UnixMilli(), team, conversation)
}

// Reach extends coverage back to oldest: every message from oldest to
// newest_ts is stored. It never moves the boundary forward.
func Reach(ctx context.Context, db DB, team, conversation, oldest string, now time.Time) error {
	return update(ctx, db, `UPDATE coverage SET oldest_ts = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ? AND (oldest_ts IS NULL OR oldest_ts > ?)`,
		oldest, now.UnixMilli(), team, conversation, oldest)
}

// FinishWindow ends hydration: coverage reaches oldest, and a hydrating
// conversation turns stale until the feed reconciles it.
func FinishWindow(ctx context.Context, db DB, team, conversation, oldest string, now time.Time) error {
	if err := Reach(ctx, db, team, conversation, oldest, now); err != nil {
		return err
	}
	return update(ctx, db, `UPDATE coverage SET state = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ? AND state = ?`,
		string(Stale), now.UnixMilli(), team, conversation, string(Hydrating))
}

// Exhaust records that Slack returns nothing older than the coverage
// boundary. A non-empty reason (ReasonPlanLimit) freezes the conversation as
// partial: older history may exist but is out of reach.
func Exhaust(ctx context.Context, db DB, team, conversation, reason string, now time.Time) error {
	if reason == "" {
		return update(ctx, db, `UPDATE coverage SET history_exhausted = 1, history_capped = 0, updated_at = ?
			WHERE team_id = ? AND conversation_id = ?`, now.UnixMilli(), team, conversation)
	}
	return update(ctx, db, `UPDATE coverage SET history_exhausted = 1, history_capped = 0, state = ?, reason = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ?`, string(Partial), reason, now.UnixMilli(), team, conversation)
}

// Cap stops the history pass at the conversation's history floor: coverage reaches
// the floor (a boundary, like a window's end) and the history is exhausted
// as capped. The state is untouched; older messages exist on Slack.
func Cap(ctx context.Context, db DB, team, conversation, floor string, now time.Time) error {
	if err := Reach(ctx, db, team, conversation, floor, now); err != nil {
		return err
	}
	return update(ctx, db, `UPDATE coverage SET history_exhausted = 1, history_capped = 1, updated_at = ?
		WHERE team_id = ? AND conversation_id = ?`, now.UnixMilli(), team, conversation)
}

// Reopen resumes the history pass of a capped conversation whose floor
// moved older: the pass continues from oldest_ts.
func Reopen(ctx context.Context, db DB, team, conversation string, now time.Time) error {
	return update(ctx, db, `UPDATE coverage SET history_exhausted = 0, history_capped = 0, updated_at = ?
		WHERE team_id = ? AND conversation_id = ? AND history_capped = 1`, now.UnixMilli(), team, conversation)
}

// CapRaised reports whether a capped conversation's floor moved older than
// where it stopped, so its history pass has more to fetch.
func CapRaised(r *Row, floor string) bool {
	return r.HistoryCapped && floor != "" && r.OldestTS > floor
}

// HistoryDone reports whether a conversation's history reaches what floor
// asks for: Slack returned nothing older, or it stopped at floor.
func HistoryDone(r *Row, floor string) bool {
	return r.HistoryExhausted && !CapRaised(r, floor)
}

// HistoryPending reports whether a conversation's history is still being
// fetched down to floor: a member conversation in its first window, an
// unjoined public channel before its first rescan, or either short of
// floor. The planner, sync status, and read freshness share it.
func HistoryPending(r *Row, member bool, floor string) bool {
	if member && r.State == Hydrating || !member && r.NewestTS == "" {
		return true
	}
	return !HistoryDone(r, floor)
}

// Rescanned moves the newest end of coverage to newest, read from Slack at
// at: everything up to newest is stored.
func Rescanned(ctx context.Context, db DB, team, conversation, newest string, at, now time.Time) error {
	return update(ctx, db, `UPDATE coverage SET newest_ts = ?, last_rescan_at = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ?`, newest, at.UnixMilli(), now.UnixMilli(), team, conversation)
}

// Stepped records a history step's commit at now; the history planner
// orders its rings by it.
func Stepped(ctx context.Context, db DB, team, conversation string, now time.Time) error {
	return update(ctx, db, `UPDATE coverage SET stepped_at = ? WHERE team_id = ? AND conversation_id = ?`,
		now.UnixNano(), team, conversation)
}

// Freeze marks the conversation partial for reason; a membership flip
// unfreezes it.
func Freeze(ctx context.Context, db DB, team, conversation, reason string, now time.Time) error {
	return update(ctx, db, `UPDATE coverage SET state = ?, reason = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ?`, string(Partial), reason, now.UnixMilli(), team, conversation)
}

func update(ctx context.Context, db DB, query string, args ...any) error {
	if _, err := db.ExecContext(ctx, query, args...); err != nil {
		return fmt.Errorf("update coverage: %w", err)
	}
	return nil
}
