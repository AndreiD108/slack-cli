// Package mutate runs remote mutations: it reserves an attempt durably
// before Slack is contacted, sends the write once, checks Slack's state
// afterwards, records the outcome on the attempt, and applies the change to
// the local store through internal/apply.
package mutate

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Budget bounds one mutation from the Slack write through its check. The
// work does not stop when the requesting CLI goes away, so the attempt
// always reaches a recorded state.
const Budget = 90 * time.Second

// recheckDelay is the wait before a contradicting check runs once more.
const recheckDelay = 2 * time.Second

// recordBudget bounds each write of an attempt's state, apart from Budget,
// so a write that used up its budget is still recorded.
const recordBudget = 10 * time.Second

// Mutator runs mutations for every login.
type Mutator struct {
	Store   *store.Store
	Reads   *reads.Reader
	Applier *apply.Applier
	Log     *slog.Logger
	// Sleep waits between checks; tests shorten it. Default a timer.
	Sleep func(ctx context.Context, d time.Duration)
	// Budget overrides the package Budget; tests shorten it.
	Budget time.Duration
	// UploadLimit caps each uploaded file in bytes; default
	// config.DefaultUploadLimit.
	UploadLimit int64
}

// Login is the login a mutation acts for, pinned when its consent code was
// verified: writes under a replaced session fail.
type Login struct {
	Name      string
	Workspace string
	UserID    string
	Scope     store.Scope
	Reads     reads.Scope
	Slack     *slackapi.Client
}

func (l Login) target() apply.Target {
	return apply.Target{Login: l.Name, Workspace: l.Workspace, TeamID: l.Scope.TeamID, UserID: l.UserID, Scope: l.Scope}
}

// operation is one mutation: its identity and the steps that perform it.
type operation struct {
	name   string
	target any
	// verify is the next step an uncertain outcome names: how to find out
	// whether Slack applied the write.
	verify string
	// allowance extends the budget, for writes that upload files.
	allowance time.Duration
	// send performs the Slack write and returns a summary of Slack's reply.
	send func(ctx context.Context) (summary any, err error)
	// check reads Slack's state after the write. It returns the reply and
	// the events that apply the change locally, a *mismatch when Slack's
	// state contradicts the write, or another error when it cannot read.
	check func(ctx context.Context) (reply any, events []apply.Event, err error)
}

// mismatch is a check that ran and saw Slack's state contradict the write.
type mismatch struct {
	message  string
	observed map[string]any
}

func (m *mismatch) Error() string { return m.message }

var attemptID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

// run reserves the attempt, then sends, checks, and records op. A known
// attempt id returns its stored outcome without contacting Slack.
func (m *Mutator) run(ctx context.Context, l Login, id string, op operation) (any, error) {
	if !attemptID.MatchString(id) {
		return nil, failure.New(failure.Usage, fmt.Sprintf("attempt id %q is not 8 to 64 letters, digits, - or _", id),
			"omit --attempt-id to get a fresh one, or pass the attempt_id an earlier reply named")
	}
	target, err := json.Marshal(op.target)
	if err != nil {
		return nil, err
	}
	var stored attempts.Attempt
	var created bool
	if err := m.Store.WriteTeam(ctx, l.Scope, func(tx *store.TeamTx) error {
		var err error
		stored, created, err = attempts.ReserveAttempt(tx, attempts.Attempt{ID: id, Login: l.Name, Operation: op.name, Target: target})
		return err
	}); err != nil {
		if errors.Is(err, store.ErrStaleGeneration) {
			return nil, failure.Wrap(failure.Conflict, fmt.Sprintf("login %q got a new session during this request; nothing was sent", l.Name),
				"rerun the command", err)
		}
		return nil, err
	}
	if !created {
		return m.replay(ctx, stored, l, op.name, target, op.verify)
	}

	// Past the reservation the write must finish and be recorded even when
	// the CLI disconnects.
	budget := Budget
	if m.Budget > 0 {
		budget = m.Budget
	}
	budget += op.allowance
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget)
	defer cancel()
	// The consent code authorized the session it was verified against; a
	// re-login since must not send this write with the new credentials.
	summary, err := op.send(slackapi.PinGeneration(ctx, l.Scope.Generation))
	if err != nil {
		return nil, m.sendFailed(ctx, l, id, op, err)
	}
	slack, err := json.Marshal(summary)
	if err != nil {
		return nil, err
	}
	if err := m.move(ctx, id, attempts.AttemptSent, slack, nil); err != nil {
		m.Log.Error("cannot record a sent mutation", "login", l.Name, "attempt", id, "error", err)
		return nil, uncertain(id, fmt.Sprintf("Slack accepted %s but the daemon could not record it", op.name), op.verify)
	}

	reply, events, err := op.check(ctx)
	if _, ok := errors.AsType[*mismatch](err); ok {
		m.sleep(ctx, recheckDelay)
		reply, events, err = op.check(ctx)
	}
	if err != nil {
		f := checkFailure(err, l, id, op)
		state := attempts.AttemptUncertain
		if _, ok := errors.AsType[*mismatch](err); ok {
			state = attempts.AttemptFailed
		}
		return nil, m.fail(ctx, l, id, state, nil, f)
	}
	left := m.applyLocal(ctx, l, events)
	raw, err := json.Marshal(reply)
	out := json.RawMessage(raw)
	if err == nil && len(left) > 0 {
		out, err = withLocalPending(out, true)
	}
	if err != nil {
		return nil, err
	}
	if err := m.confirm(ctx, id, out, left); err != nil {
		m.Log.Error("cannot record a confirmed mutation", "login", l.Name, "attempt", id, "error", err)
		return nil, uncertain(id, fmt.Sprintf("Slack applied %s but the daemon could not record it", op.name), op.verify)
	}
	return out, nil
}

// sendFailed records a write that Slack refused, that never left, or whose
// outcome is unknown.
func (m *Mutator) sendFailed(ctx context.Context, l Login, id string, op operation, err error) error {
	if _, ok := errors.AsType[*slackapi.AmbiguousError](err); ok {
		f := uncertain(id, fmt.Sprintf("Slack may or may not have applied %s: its reply was lost", op.name), op.verify)
		return m.fail(ctx, l, id, attempts.AttemptUncertain, nil, f)
	}
	f := slackFailure(err, l, op.name)
	var slack json.RawMessage
	if se, ok := errors.AsType[*slackapi.SlackError](err); ok {
		slack, _ = json.Marshal(map[string]any{"ok": false, "error": se.Code})
	}
	return m.fail(ctx, l, id, attempts.AttemptFailed, slack, withAttempt(f, id, attempts.AttemptFailed))
}

// fail records f as the attempt's outcome in state and returns it.
func (m *Mutator) fail(ctx context.Context, l Login, id string, state attempts.AttemptState, slack json.RawMessage, f *failure.Error) error {
	f = m.withUploadProgress(ctx, id, f)
	body, err := json.Marshal(wire.ErrorBody{Class: f.Class, Message: f.Message, NextStep: f.NextStep, Details: f.Details})
	if err != nil {
		return err
	}
	if err := m.move(ctx, id, state, slack, body); err != nil {
		m.Log.Error("cannot record a mutation outcome", "login", l.Name, "attempt", id, "error", err)
		return uncertain(id, f.Message+"; the daemon could not record this outcome",
			"`slack-cli attempts get "+id+"` will not show it; check Slack's state with a read before writing again")
	}
	return f
}

func (m *Mutator) move(ctx context.Context, id string, state attempts.AttemptState, slack, result json.RawMessage) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordBudget)
	defer cancel()
	return m.Store.Write(ctx, func(tx *store.Tx) error {
		return attempts.MoveAttempt(tx, id, state, slack, result)
	})
}

// replay answers a request whose attempt id is already recorded.
func (m *Mutator) replay(ctx context.Context, a attempts.Attempt, l Login, op string, target json.RawMessage, verify string) (any, error) {
	if a.Login != l.Name || a.TeamID != l.Scope.TeamID || a.Operation != op || !sameJSON(a.Target, target) {
		return nil, failure.New(failure.Usage,
			fmt.Sprintf("attempt id %s belongs to %s on another target, login, or workspace", a.ID, a.Operation),
			"omit --attempt-id: every new write gets its own; `slack-cli attempts get "+a.ID+"` shows the earlier one").
			WithDetails(map[string]any{wire.DetailAttemptID: a.ID})
	}
	switch a.State {
	case attempts.AttemptConfirmed:
		if a.Local != nil {
			return m.retryLocal(ctx, l, a)
		}
		return a.Outcome, nil
	case attempts.AttemptFailed:
		return nil, storedFailure(a)
	}
	return nil, uncertain(a.ID, fmt.Sprintf("attempt %s of %s never got a confirmed outcome; Slack may or may not have applied it", a.ID, op), verify)
}

func (m *Mutator) sleep(ctx context.Context, d time.Duration) {
	if m.Sleep != nil {
		m.Sleep(ctx, d)
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
	case <-ctx.Done():
	}
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return bytes.Equal(a, b)
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return bytes.Equal(xa, ya)
}
