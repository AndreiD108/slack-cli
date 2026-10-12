package inbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	mathrand "math/rand/v2"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const requestTimeout = 15 * time.Second

// RenderDelivery resolves batch references to current content outside the writer transaction.
type RenderDelivery func(context.Context, *Batch) (wire.InboxBatch, error)

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) delay(attempt int) time.Duration {
	r := mathrand.Float64()
	if s.Random != nil {
		r = s.Random()
	}
	return retryDelay(attempt, r)
}

func retryDelay(attempt int, r float64) time.Duration {
	base := 300 * time.Second
	if attempt <= 6 {
		base = 5 * time.Second * time.Duration(1<<max(0, attempt-1))
	}
	return time.Duration(float64(base) * (0.5 + 0.5*r))
}

func (s *Service) prepare(ctx context.Context, scope store.Scope, user, name string) (*Inbox, time.Duration, error) {
	var out *Inbox
	var delay time.Duration
	err := s.withInbox(ctx, scope, user, name, func(t *store.TeamTx, v Inbox) error {
		w := v.Webhook
		if w == nil || w.Paused || (w.NextRetryAt != nil && s.now().Before(*w.NextRetryAt)) {
			return nil
		}
		if v.Pending == nil {
			entries, end, err := t.CollectJournal(v.Position, v.EventTypes, w.BatchSize)
			if err != nil {
				return err
			}
			if end.Sequence == v.Position.Sequence {
				return nil
			}
			if len(entries) == 0 {
				return advanceDelivery(t, v, end.Sequence, false)
			}
			if len(entries) < w.BatchSize && s.now().Before(entries[0].RecordedAt.Add(time.Duration(w.MaxWaitSeconds)*time.Second)) {
				return nil
			}
			v.Pending = &Batch{ID: rand.Text(), Start: v.Position, End: end, Entries: entries, SelectionRevision: v.SelectionRevision}
			v.Pending.AckCursor = ackCursor(v, v.Pending.ID)
			if err := savePending(t, v); err != nil {
				return err
			}
		}
		if len(v.Pending.Entries) == 0 {
			return advanceDelivery(t, v, v.Pending.End.Sequence, false)
		}
		w.AttemptCount++
		delay = s.delay(w.AttemptCount)
		next := s.now().Add(requestTimeout + delay)
		w.NextRetryAt = &next
		if err := saveWebhook(t, v); err != nil {
			return err
		}
		out = &v
		return nil
	})
	return out, delay, err
}

func savePending(t *store.TeamTx, v Inbox) error {
	b, err := json.Marshal(v.Pending)
	if err != nil {
		return err
	}
	result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET pending_json=? WHERE team_id=? AND user_id=? AND name=? AND generation=?`, string(b), t.Team(), v.Position.UserID, v.Name, v.Generation)
	return inboxChanged(result, err)
}

func sameDelivery(current, captured Inbox) bool {
	return current.Generation == captured.Generation && current.AckGeneration == captured.AckGeneration &&
		current.Webhook != nil && !current.Webhook.Paused && current.Webhook.Generation == captured.Webhook.Generation &&
		current.Pending != nil && current.Pending.ID == captured.Pending.ID && current.Pending.AckCursor == captured.Pending.AckCursor
}

func advanceDelivery(t *store.TeamTx, v Inbox, end int64, delivered bool) error {
	now := t.Now().UTC()
	result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET acknowledged_sequence=?,pending_json=NULL,last_acknowledged_at=? WHERE team_id=? AND user_id=? AND name=? AND generation=?`, end, now.UnixMilli(), t.Team(), v.Position.UserID, v.Name, v.Generation)
	if err := inboxChanged(result, err); err != nil {
		return err
	}
	v.Pending = nil
	if v.Webhook != nil {
		v.Webhook.Payload = nil
		v.Webhook.AttemptCount = 0
		v.Webhook.NextRetryAt = nil
		v.Webhook.LastFailure = ""
		if delivered {
			v.Webhook.LastDeliveredAt = &now
		}
	}
	return saveWebhook(t, v)
}

func (s *Service) deliver(ctx context.Context, scope store.Scope, user, name string, render RenderDelivery) {
	v, delay, err := s.prepare(ctx, scope, user, name)
	if err != nil || v == nil {
		return
	}
	failure := ""
	var retryAfter time.Time
	if len(v.Webhook.Payload) == 0 {
		body, err := render(ctx, v.Pending)
		if err != nil {
			failure = "could not prepare the batch locally; delivery will retry"
		} else {
			body.Name, body.BatchID, body.AckCursor = name, v.Pending.ID, v.Pending.AckCursor
			payload, err := json.Marshal(wire.InboxDelivery{Schema: "slack-cli/v1", Kind: "inbox_batch", InboxBatch: body})
			if err != nil {
				failure = "could not prepare the batch locally; delivery will retry"
			} else {
				saved := false
				err = s.withInbox(ctx, scope, user, name, func(t *store.TeamTx, current Inbox) error {
					if !sameDelivery(current, *v) {
						return nil
					}
					current.Webhook.Payload = payload
					if err := saveWebhook(t, current); err != nil {
						return err
					}
					saved = true
					return nil
				})
				if err != nil || !saved {
					return
				}
				v.Webhook.Payload = payload
			}
		}
	}
	if failure == "" {
		var bearer []byte
		if len(v.Webhook.Secret) > 0 {
			bearer, err = auth.OpenSecret(ctx, secretBinding(*v), v.Webhook.Secret)
			if err != nil {
				failure = "cannot decrypt webhook authentication"
			}
		}
		if failure == "" {
			failure, retryAfter = postDelivery(ctx, v.Webhook.URL, string(bearer), v.Webhook.Payload, v.Pending.AckCursor, s.now)
		}
	}
	if ctx.Err() != nil {
		return
	}
	_ = s.completeDelivery(ctx, scope, user, *v, failure, delay, retryAfter)
}

func (s *Service) completeDelivery(ctx context.Context, scope store.Scope, user string, v Inbox, failure string, delay time.Duration, retryAfter time.Time) error {
	return s.withInbox(ctx, scope, user, v.Name, func(t *store.TeamTx, current Inbox) error {
		if !sameDelivery(current, v) {
			return nil
		}
		if failure == "" {
			return advanceDelivery(t, current, current.Pending.End.Sequence, true)
		}
		next := s.now().Add(delay)
		if retryAfter.After(next) {
			next = retryAfter
		}
		current.Webhook.NextRetryAt = &next
		current.Webhook.LastFailure = failure
		return saveWebhook(t, current)
	})
}
