package inbox

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Batch freezes references and an examined range, not message content.
type Batch struct {
	ID                string
	Start             store.JournalPosition
	End               store.JournalPosition
	Entries           []store.JournalEntry
	SelectionRevision int64
	AckCursor         string
}

// Collect returns the durable pending batch without advancing acknowledged progress.
func (s *Service) Collect(ctx context.Context, scope store.Scope, user, name string, limit int) (*Batch, error) {
	if limit < 1 || limit > wire.MaxLimit {
		return nil, failure.New(failure.Usage, "inbox limit is out of range", "see `slack-cli inbox read --help` for the limit range")
	}
	var batch *Batch
	err := s.withInbox(ctx, scope, user, name, func(t *store.TeamTx, v Inbox) error {
		if err := manual(v); err != nil {
			return err
		}
		batch = v.Pending
		if batch == nil {
			entries, end, err := t.CollectJournal(v.Position, v.EventTypes, limit)
			if err != nil {
				return err
			}
			if end.Sequence > v.Position.Sequence {
				batch = &Batch{ID: rand.Text(), Start: v.Position, End: end, Entries: entries, SelectionRevision: v.SelectionRevision}
				batch.AckCursor = ackCursor(v, batch.ID)
			}
		}
		var pending any
		state := "idle"
		if batch != nil {
			b, err := json.Marshal(batch)
			if err != nil {
				return err
			}
			pending, state = string(b), "pending"
		}
		result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET pending_json = ?, last_collected_at = ?, delivery_state = ?
			WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`, pending, t.Now().UnixMilli(), state, t.Team(), user, name, v.Generation)
		return inboxChanged(result, err)
	})
	return batch, err
}

// Acknowledge consumes only the range authorized by a durable pending token.
func (s *Service) Acknowledge(ctx context.Context, scope store.Scope, user, name, cursor string) (wire.InboxAcknowledged, error) {
	reply := wire.InboxAcknowledged{Name: name}
	if cursor == "" {
		return reply, failure.New(failure.Usage, "acknowledgement cursor is required", "pass ack_cursor from `slack-cli inbox read` unchanged")
	}
	err := s.withInbox(ctx, scope, user, name, func(t *store.TeamTx, v Inbox) error {
		if err := manual(v); err != nil {
			return err
		}
		var done bool
		err := t.SQL().QueryRowContext(t.Context(), `SELECT EXISTS (SELECT 1 FROM inbox_acknowledgements
			WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ? AND ack_generation = ? AND token = ?)`,
			t.Team(), user, name, v.Generation, v.AckGeneration, cursor).Scan(&done)
		if err != nil {
			return err
		}
		if done {
			reply.Acknowledged, reply.Cursor = true, Cursor(v.Position)
			return nil
		}
		if v.Pending == nil || v.Pending.AckCursor != cursor {
			return failure.New(failure.Conflict, "acknowledgement cursor is stale or belongs to another batch", "run `slack-cli inbox read "+name+"` and process its batch before acknowledging")
		}
		_, err = t.SQL().ExecContext(t.Context(), `INSERT INTO inbox_acknowledgements (team_id,user_id,name,generation,ack_generation,token) VALUES (?,?,?,?,?,?)`, t.Team(), user, name, v.Generation, v.AckGeneration, cursor)
		if err != nil {
			return err
		}
		result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET acknowledged_sequence = ?, pending_json = NULL,
			last_acknowledged_at = ?, delivery_state = 'idle' WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`,
			v.Pending.End.Sequence, t.Now().UnixMilli(), t.Team(), user, name, v.Generation)
		if err := inboxChanged(result, err); err != nil {
			return err
		}
		reply.Acknowledged, reply.Cursor = true, Cursor(v.Pending.End)
		return nil
	})
	return reply, err
}

// InvalidatePurged clears every pending batch of the team that lost a member
// to an age purge, with its webhook payload and retry state; progress stays,
// so the next collection builds a new batch. Run it in the purge's
// transaction, with the team's workers stopped.
func InvalidatePurged(t *store.TeamTx) (int, error) {
	rows, err := t.SQL().QueryContext(t.Context(), `SELECT user_id, name, generation, pending_json, webhook_json
		FROM inboxes WHERE team_id = ? AND pending_json IS NOT NULL`, t.Team())
	if err != nil {
		return 0, err
	}
	var stale []Inbox
	for rows.Next() {
		var v Inbox
		var pending string
		var webhook sql.NullString
		if err := rows.Scan(&v.Position.UserID, &v.Name, &v.Generation, &pending, &webhook); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if err := json.Unmarshal([]byte(pending), &v.Pending); err != nil {
			_ = rows.Close()
			return 0, err
		}
		if webhook.Valid {
			if err := json.Unmarshal([]byte(webhook.String), &v.Webhook); err != nil {
				_ = rows.Close()
				return 0, err
			}
		}
		stale = append(stale, v)
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	n := 0
	for _, v := range stale {
		seqs := make([]int64, len(v.Pending.Entries))
		for i, e := range v.Pending.Entries {
			seqs[i] = e.Sequence
		}
		lost, err := t.JournalMissing(v.Position.UserID, seqs)
		if err != nil {
			return n, err
		}
		if !lost {
			continue
		}
		n++
		if v.Webhook == nil {
			result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET pending_json = NULL, delivery_state = 'idle'
				WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`, t.Team(), v.Position.UserID, v.Name, v.Generation)
			if err := inboxChanged(result, err); err != nil {
				return n, err
			}
			continue
		}
		if _, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET pending_json = NULL
			WHERE team_id = ? AND user_id = ? AND name = ? AND generation = ?`, t.Team(), v.Position.UserID, v.Name, v.Generation); err != nil {
			return n, err
		}
		v.Webhook.Generation = rand.Text()
		v.Webhook.Payload, v.Webhook.AttemptCount, v.Webhook.NextRetryAt, v.Webhook.LastFailure = nil, 0, nil, ""
		v.Pending = nil
		if err := saveWebhook(t, v); err != nil {
			return n, err
		}
	}
	return n, nil
}

func ackCursor(v Inbox, id string) string {
	scope, _ := json.Marshal(struct {
		Identity                        store.JournalIdentity
		Name, Generation, AckGeneration string
	}{v.Position.JournalIdentity, v.Name, v.Generation, v.AckGeneration})
	return (wire.Cursor{Command: "inbox ack", Scope: string(scope), After: rand.Text(), ID: id, Dir: wire.CursorNext}).Encode()
}

func manual(v Inbox) error {
	if v.DeliveryMode != "manual" {
		return failure.New(failure.Conflict, "inbox is attached to a webhook", "remove the webhook with `slack-cli inbox webhook remove "+v.Name+"` before using inbox read or ack")
	}
	return nil
}

func (s *Service) withInbox(ctx context.Context, scope store.Scope, user, name string, fn func(*store.TeamTx, Inbox) error) error {
	if !namePattern.MatchString(name) {
		return usage("invalid inbox name")
	}
	err := s.Store.WriteTeam(ctx, scope, func(t *store.TeamTx) error {
		b, err := t.Journal(user)
		if err != nil {
			return err
		}
		rows, err := Inboxes(t, b.Head.JournalIdentity, name)
		if err != nil {
			return err
		}
		if len(rows) == 0 {
			return ErrInboxNotFound
		}
		return fn(t, rows[0])
	})
	if errors.Is(err, ErrInboxNotFound) {
		return failure.New(failure.NotFound, "inbox not found", "run `slack-cli inbox list` with the intended --login")
	}
	if errors.Is(err, store.ErrJournalIdentity) || errors.Is(err, store.ErrStaleGeneration) || errors.Is(err, store.ErrUnbound) {
		return failure.New(failure.Conflict, "archive identity changed", "select the intended --login and rerun `slack-cli inbox list`")
	}
	return err
}
