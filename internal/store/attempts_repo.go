package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// AttemptState is where a remote mutation attempt stands.
type AttemptState string

// Attempt states. reserved: recorded, Slack maybe not contacted; sent:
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
func (t *TeamTx) ReserveAttempt(a Attempt) (Attempt, bool, error) {
	res, err := t.exec(`INSERT INTO attempts (id, team_id, login, operation, target, state, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT (id) DO NOTHING`,
		a.ID, t.team, a.Login, a.Operation, rawJSON(a.Target), AttemptReserved, t.now.UnixMilli(), t.now.UnixMilli())
	if err != nil {
		return Attempt{}, false, fmt.Errorf("reserve attempt %s: %w", a.ID, err)
	}
	if n, err := res.RowsAffected(); err != nil || n == 0 {
		if err != nil {
			return Attempt{}, false, fmt.Errorf("reserve attempt %s: %w", a.ID, err)
		}
		stored, err := scanAttempt(t.queryRow(attemptSelect+` WHERE id = ?`, a.ID))
		return stored, false, err
	}
	a.TeamID, a.State, a.CreatedAt, a.UpdatedAt = t.team, AttemptReserved, t.now, t.now
	return a, true, nil
}

// MoveAttempt moves an open attempt to state, storing Slack's reply summary
// and the outcome when non-nil. A final attempt never moves. It is not
// generation-gated: a write already sent is recorded even after a re-login.
func (t *Tx) MoveAttempt(id string, state AttemptState, slack, outcome json.RawMessage) error {
	var from AttemptState
	if err := t.queryRow(`SELECT state FROM attempts WHERE id = ?`, id).Scan(&from); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("move attempt %s: %w", id, ErrNotFound)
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
	if _, err := t.exec(`UPDATE attempts SET state = ?, slack = COALESCE(?, slack), outcome = COALESCE(?, outcome),
		updated_at = ? WHERE id = ?`, state, nullJSON(slack), nullJSON(outcome), t.now.UnixMilli(), id); err != nil {
		return fmt.Errorf("move attempt %s: %w", id, err)
	}
	return nil
}

// SetAttemptLocal stores a confirmed attempt's unapplied local events
// (nil clears them) with the outcome now served.
func (t *Tx) SetAttemptLocal(id string, local, outcome json.RawMessage) error {
	res, err := t.exec(`UPDATE attempts SET local = ?, outcome = ?, updated_at = ? WHERE id = ? AND state = ?`,
		nullJSON(local), string(outcome), t.now.UnixMilli(), id, AttemptConfirmed)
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
func (t *Tx) UncertainOpenAttempts() (int64, error) {
	res, err := t.exec(`UPDATE attempts SET state = ?, updated_at = ? WHERE state IN (?, ?)`,
		AttemptUncertain, t.now.UnixMilli(), AttemptReserved, AttemptSent)
	if err != nil {
		return 0, fmt.Errorf("mark open attempts uncertain: %w", err)
	}
	return res.RowsAffected()
}

// Attempt reads one attempt by id; ErrNotFound when absent.
func (s *Store) Attempt(ctx context.Context, id string) (Attempt, error) {
	a, err := scanAttempt(s.reader.QueryRowContext(ctx, attemptSelect+` WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return Attempt{}, fmt.Errorf("attempt %s: %w", id, ErrNotFound)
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
