// Package coverage owns the coverage and gaps tables: how far back each
// conversation's archive reaches, its sync state, and known gaps. Functions
// take the caller's transaction, so a state change commits with the data
// change that caused it.
package coverage

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// DB is a transaction or pool; *sql.Tx and *sql.DB satisfy it.
type DB interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// State is a conversation's sync state.
type State string

// Coverage states.
const (
	Current   State = "current"   // reconciled; nothing known missing
	Hydrating State = "hydrating" // history fetch in progress
	Stale     State = "stale"     // not refreshed since it may have changed
	Gap       State = "gap"       // known missing range under repair
	Partial   State = "partial"   // frozen; Reason says why
)

// ReasonLeftPrivate freezes a private conversation the member left: it can
// no longer be read or rescanned until a re-invite.
const ReasonLeftPrivate = "left_private"

// ReasonNotMember freezes an unjoined public channel whose history Slack
// refuses to a non-member; a join makes it readable.
const ReasonNotMember = "not_member"

// Range is a Slack timestamp range, From <= To.
type Range struct {
	From string
	To   string
}

// Row is one conversation's coverage.
type Row struct {
	TeamID           string
	ConversationID   string
	OldestTS         string // oldest message timestamp covered; "" when none
	NewestTS         string
	HistoryExhausted bool // nothing older than OldestTS is fetched: Slack has none, or the history cap
	HistoryCapped    bool // the exhaustion is the login's history cap; OldestTS is the floor it stopped at
	State            State
	Reason           string
	LastReconciledAt time.Time // zero when never
	LastRescanAt     time.Time
	GapBefore        *Range // a gap reconciliation could only partly repair
}

// Ensure creates the conversation's coverage row in state unless it exists.
func Ensure(ctx context.Context, db DB, team, conversation string, state State, now time.Time) error {
	_, err := db.ExecContext(ctx, `INSERT INTO coverage (team_id, conversation_id, state, updated_at)
		VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`, team, conversation, string(state), now.UnixMilli())
	if err != nil {
		return fmt.Errorf("create coverage: %w", err)
	}
	return nil
}

// OnMembership applies a membership flip: joining starts a new hydration; leaving
// a public channel leaves it stale for rescans; leaving a private or group
// conversation freezes it as partial, since it can no longer be read. The
// covered range is kept: a later pass extends it rather than refetching it.
func OnMembership(ctx context.Context, db DB, team, conversation string, joined, public bool, now time.Time) error {
	state, reason := Hydrating, ""
	switch {
	case joined:
	case public:
		state = Stale
	default:
		state, reason = Partial, ReasonLeftPrivate
	}
	if err := Ensure(ctx, db, team, conversation, state, now); err != nil {
		return err
	}
	_, err := db.ExecContext(ctx, `UPDATE coverage SET state = ?, reason = ?, updated_at = ?
		WHERE team_id = ? AND conversation_id = ?`, string(state), nullable(reason), now.UnixMilli(), team, conversation)
	if err != nil {
		return fmt.Errorf("set coverage state: %w", err)
	}
	return nil
}

// Get reads one coverage row; ok is false when the conversation has none.
func Get(ctx context.Context, db DB, team, conversation string) (row Row, ok bool, err error) {
	var oldest, newest, reason, gapFrom, gapTo sql.NullString
	var reconciled, rescan sql.NullInt64
	var exhausted, capped int
	err = db.QueryRowContext(ctx, `SELECT oldest_ts, newest_ts, history_exhausted, history_capped, state, reason,
		last_reconciled_at, last_rescan_at, gap_before_from, gap_before_to
		FROM coverage WHERE team_id = ? AND conversation_id = ?`, team, conversation).
		Scan(&oldest, &newest, &exhausted, &capped, &row.State, &reason, &reconciled, &rescan, &gapFrom, &gapTo)
	if errors.Is(err, sql.ErrNoRows) {
		return Row{}, false, nil
	}
	if err != nil {
		return Row{}, false, fmt.Errorf("read coverage: %w", err)
	}
	row.TeamID, row.ConversationID = team, conversation
	row.OldestTS, row.NewestTS, row.Reason = oldest.String, newest.String, reason.String
	row.HistoryExhausted, row.HistoryCapped = exhausted == 1, capped == 1
	row.LastReconciledAt, row.LastRescanAt = millis(reconciled), millis(rescan)
	if gapFrom.Valid {
		row.GapBefore = &Range{From: gapFrom.String, To: gapTo.String}
	}
	return row, true, nil
}

func millis(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64)
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}
