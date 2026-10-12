package mutate

import (
	"context"
	"encoding/json"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// applyLocal applies a confirmed write's events to the local store under its
// own bounded context and returns the events that failed.
func (m *Mutator) applyLocal(ctx context.Context, l Login, events []apply.Event) []apply.Event {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordBudget)
	defer cancel()
	var left []apply.Event
	for _, ev := range events {
		if _, err := m.Applier.Apply(ctx, l.target(), ev); err != nil {
			m.Log.Warn("cannot apply a confirmed write locally", "login", l.Name, "kind", ev.Kind, "error", err)
			left = append(left, ev)
		}
	}
	return left
}

// retryable are the event kinds the store orders on its own, so applying a
// saved one late cannot undo a newer change: a deleted message stays deleted
// and edits order by edited.ts. Membership and reactions have no such fence.
var retryable = map[string]bool{
	apply.KindMessage: true, apply.KindMessageChanged: true, apply.KindMessageDeleted: true,
	"im_open": true, "mpim_open": true,
	personal.KindDraftObserved: true,
}

// confirm records a checked write as confirmed with the outcome it serves,
// keeping the events the local store has not taken that a replay may apply.
func (m *Mutator) confirm(ctx context.Context, id string, out json.RawMessage, left []apply.Event) error {
	var keep []apply.Event
	for _, ev := range left {
		if retryable[ev.Kind] {
			keep = append(keep, ev)
		}
	}
	local, err := localEvents(keep)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordBudget)
	defer cancel()
	return m.Store.Write(ctx, func(tx *store.Tx) error {
		if err := attempts.MoveAttempt(tx, id, attempts.AttemptConfirmed, nil, out); err != nil {
			return err
		}
		if local == nil {
			return nil
		}
		return attempts.SetAttemptLocal(tx, id, local, out)
	})
}

// retryLocal applies a confirmed attempt's stored local events again, with
// no Slack call, and returns the outcome to serve.
func (m *Mutator) retryLocal(ctx context.Context, l Login, a attempts.Attempt) (json.RawMessage, error) {
	var events []apply.Event
	if err := json.Unmarshal(a.Local, &events); err != nil {
		return nil, err
	}
	left := m.applyLocal(ctx, l, events)
	if len(left) == len(events) {
		return a.Outcome, nil
	}
	out, err := withLocalPending(a.Outcome, len(left) > 0)
	if err != nil {
		return nil, err
	}
	local, err := localEvents(left)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordBudget)
	defer cancel()
	if err := m.Store.Write(ctx, func(tx *store.Tx) error { return attempts.SetAttemptLocal(tx, a.ID, local, out) }); err != nil {
		// Applied events are duplicates on the next try, so retrying is safe.
		m.Log.Error("cannot record a local update", "attempt", a.ID, "error", err)
		return a.Outcome, nil
	}
	return out, nil
}

func localEvents(events []apply.Event) (json.RawMessage, error) {
	if len(events) == 0 {
		return nil, nil
	}
	return json.Marshal(events)
}

// withLocalPending sets or clears local_pending on a stored reply: a change
// Slack holds that the local archive did not take.
func withLocalPending(out json.RawMessage, pending bool) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(out, &obj); err != nil {
		return nil, err
	}
	if pending {
		obj[wire.FieldLocalPending] = json.RawMessage("true")
	} else {
		delete(obj, wire.FieldLocalPending)
	}
	return json.Marshal(obj)
}
