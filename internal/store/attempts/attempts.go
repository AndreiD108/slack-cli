package attempts

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// AttemptState is where a remote mutation attempt stands.
type AttemptState string

// Get states. reserved: recorded, Slack maybe not contacted; sent:
// Slack's reply is stored, the postcondition has not finished; confirmed and
// failed are final; uncertain: Slack may or may not have applied it.
const (
	AttemptReserved  AttemptState = "reserved"
	AttemptSent      AttemptState = "sent"
	AttemptConfirmed AttemptState = "confirmed"
	AttemptFailed    AttemptState = "failed"
	AttemptUncertain AttemptState = "uncertain"
)

// Open reports whether the attempt never reached a final answer.
func (s AttemptState) Open() bool { return s == AttemptReserved || s == AttemptSent }

// Attempt is one remote mutation, bound to its login, operation, and target.
type Attempt struct {
	ID        string
	TeamID    string
	Login     string
	Operation string
	Target    json.RawMessage
	Snapshot  json.RawMessage // source content pinned before the remote write
	State     AttemptState
	Slack     json.RawMessage // summary of Slack's reply; nil before one arrived
	Outcome   json.RawMessage // the reply or error served for a final state
	Local     json.RawMessage // confirmed: local-store events not applied yet; nil when none
	Uploads   []AttemptUpload
	CreatedAt time.Time
	UpdatedAt time.Time
}

var nextStates = map[AttemptState][]AttemptState{
	AttemptReserved: {AttemptSent, AttemptFailed, AttemptUncertain},
	AttemptSent:     {AttemptConfirmed, AttemptFailed, AttemptUncertain},
}

// ReserveAttempt records a as reserved. When the id is already recorded it
// returns that row with created false and writes nothing.
func ReserveAttempt(t *store.TeamTx, a Attempt) (Attempt, bool, error) {
	res, err := t.SQL().ExecContext(t.Context(), `INSERT INTO attempts (id, team_id, login, operation, target, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		a.ID, t.Team(), a.Login, a.Operation, rawJSON(a.Target), AttemptReserved, t.Now().UnixMilli(), t.Now().UnixMilli())
	if err != nil {
		return Attempt{}, false, fmt.Errorf("reserve attempt %s: %w", a.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return Attempt{}, false, fmt.Errorf("reserve attempt %s: %w", a.ID, err)
		}
		stored, err := scanAttempt(t.SQL().QueryRowContext(t.Context(), attemptSelect+` WHERE id = ?`, a.ID))
		return stored, false, err
	}
	a.TeamID, a.State, a.CreatedAt, a.UpdatedAt = t.Team(), AttemptReserved, t.Now(), t.Now()
	return a, true, nil
}

// MoveAttempt moves an open attempt to state, storing Slack's reply summary
// and the outcome when non-nil. A final attempt never moves. It is not
// generation-gated: a write already sent is recorded even after a re-login.
func MoveAttempt(t *store.Tx, id string, state AttemptState, slack, outcome json.RawMessage) error {
	var from AttemptState
	if err := t.SQL().QueryRowContext(t.Context(), `SELECT state FROM attempts WHERE id = ?`, id).Scan(&from); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("move attempt %s: %w", id, store.ErrNotFound)
		}
		return fmt.Errorf("move attempt %s: %w", id, err)
	}
	allowed := false
	for _, s := range nextStates[from] {
		allowed = allowed || s == state
	}
	if !allowed {
		return fmt.Errorf("move attempt %s from %s to %s: not allowed", id, from, state)
	}
	if _, err := t.SQL().ExecContext(t.Context(), `UPDATE attempts SET state = ?, slack = COALESCE(?, slack), outcome = COALESCE(?, outcome),
		updated_at = ? WHERE id = ?`, state, nullJSON(slack), nullJSON(outcome), t.Now().UnixMilli(), id); err != nil {
		return fmt.Errorf("move attempt %s: %w", id, err)
	}
	return nil
}

// SetAttemptLocal stores a confirmed attempt's unapplied local events
// (nil clears them) with the outcome now served.
func SetAttemptLocal(t *store.Tx, id string, local, outcome json.RawMessage) error {
	res, err := t.SQL().ExecContext(t.Context(), `UPDATE attempts SET local = ?, outcome = ?, updated_at = ? WHERE id = ? AND state = ?`,
		nullJSON(local), string(outcome), t.Now().UnixMilli(), id, AttemptConfirmed)
	if err != nil {
		return fmt.Errorf("set attempt %s local events: %w", id, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		return fmt.Errorf("set attempt %s local events: not a confirmed attempt", id)
	}
	return nil
}

// UncertainOpenAttempts marks every reserved or sent attempt uncertain: after
// a restart nothing will finish them, and Slack may have applied any.
func UncertainOpenAttempts(t *store.Tx) (int64, error) {
	res, err := t.SQL().ExecContext(t.Context(), `UPDATE attempts SET state = ?, updated_at = ? WHERE state IN (?, ?)`,
		AttemptUncertain, t.Now().UnixMilli(), AttemptReserved, AttemptSent)
	if err != nil {
		return 0, fmt.Errorf("mark open attempts uncertain: %w", err)
	}
	return res.RowsAffected()
}

// Get reads one attempt by id; store.ErrNotFound when absent.
func Get(s *store.Store, ctx context.Context, id string) (Attempt, error) {
	a, err := scanAttempt(s.Reader().QueryRowContext(ctx, attemptSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Attempt{}, fmt.Errorf("attempt %s: %w", id, store.ErrNotFound)
	}
	return a, err
}

const attemptSelect = `SELECT id, team_id, login, operation, target, state, slack, outcome, local, created_at, updated_at, uploads, snapshot FROM attempts`

func scanAttempt(row *sql.Row) (Attempt, error) {
	var a Attempt
	var target, uploads string
	var slack, outcome, local, snapshot sql.NullString
	var created, updated int64
	if err := row.Scan(&a.ID, &a.TeamID, &a.Login, &a.Operation, &target, &a.State, &slack, &outcome, &local, &created, &updated, &uploads, &snapshot); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return Attempt{}, err
		}
		return Attempt{}, fmt.Errorf("read attempt: %w", err)
	}
	if err := json.Unmarshal([]byte(uploads), &a.Uploads); err != nil {
		return Attempt{}, fmt.Errorf("read attempt uploads: %w", err)
	}
	a.Target = json.RawMessage(target)
	if snapshot.Valid {
		a.Snapshot = json.RawMessage(snapshot.String)
	}
	if slack.Valid {
		a.Slack = json.RawMessage(slack.String)
	}
	if outcome.Valid {
		a.Outcome = json.RawMessage(outcome.String)
	}
	if local.Valid {
		a.Local = json.RawMessage(local.String)
	}
	a.CreatedAt, a.UpdatedAt = time.UnixMilli(created), time.UnixMilli(updated)
	return a, nil
}

func nullJSON(b json.RawMessage) any {
	if b == nil {
		return nil
	}
	return string(b)
}

func rawJSON(b json.RawMessage) string {
	if len(b) == 0 {
		return "{}"
	}
	return string(b)
}
