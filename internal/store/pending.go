package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Op is what happened to the rows a pending change names.
type Op string

// Pending change operations.
const (
	OpInsert  Op = "insert"
	OpEdit    Op = "edit"
	OpDelete  Op = "delete"
	OpTier    Op = "tier"    // the conversation's search tier changed
	OpRebuild Op = "rebuild" // derived state for the conversation must be rebuilt
)

// Change is one pending_changes row.
type Change struct {
	ID             int64
	TeamID         string
	ConversationID string
	ThreadTS       string // "" for a top-level message or a conversation-wide op
	TS             string // "" for a conversation-wide op
	Op             Op
	EnqueuedAt     time.Time
}

// enqueue records a change in the same transaction as the change itself; the
// consumer is signalled after commit.
func (t *Tx) enqueue(team, conversation, threadTS, ts string, op Op) error {
	if _, err := t.exec(`INSERT INTO pending_changes (team_id, conversation_id, thread_ts, ts, op, enqueued_at)
		VALUES (?, ?, ?, ?, ?, ?)`, team, conversation, nullable(threadTS), nullable(ts), string(op), t.now.UnixMilli()); err != nil {
		return fmt.Errorf("enqueue %s change: %w", op, err)
	}
	t.enqueued = true
	return nil
}

func (s *Store) signal() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Changed receives after a commit that enqueued changes, and once at Open.
// The one consumer drains PendingChanges on each receive; the channel holds
// one token, so bursts coalesce and the producer never blocks on it.
func (s *Store) Changed() <-chan struct{} { return s.changed }

// PendingChanges returns up to limit queued changes, oldest first.
func (s *Store) PendingChanges(ctx context.Context, limit int) ([]Change, error) {
	rows, err := s.reader.QueryContext(ctx, `SELECT id, team_id, conversation_id, COALESCE(thread_ts, ''), COALESCE(ts, ''), op, enqueued_at
		FROM pending_changes ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("read pending changes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Change
	for rows.Next() {
		var c Change
		var at int64
		if err := rows.Scan(&c.ID, &c.TeamID, &c.ConversationID, &c.ThreadTS, &c.TS, &c.Op, &at); err != nil {
			return nil, fmt.Errorf("read pending changes: %w", err)
		}
		c.EnqueuedAt = time.UnixMilli(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// AckChanges deletes consumed changes. Call it in the transaction that
// commits the consumer's derived write, so a crash replays them.
func (t *Tx) AckChanges(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	q := "DELETE FROM pending_changes WHERE id IN (?" + strings.Repeat(", ?", len(ids)-1) + ")"
	if _, err := t.exec(q, args...); err != nil {
		return fmt.Errorf("ack pending changes: %w", err)
	}
	return nil
}

// Pass is one container's share of a drained batch: a thread (ThreadTS set)
// or a conversation's timeline and conversation-wide ops (ThreadTS "").
type Pass struct {
	TeamID         string
	ConversationID string
	ThreadTS       string
	Ops            []Op     // distinct, in first-seen order
	TS             []string // distinct message timestamps, in first-seen order
	IDs            []int64  // every change folded in; ack all of them
}

// Collapse folds changes into one pass per container, so a page of 999
// messages in one conversation is one pass.
func Collapse(changes []Change) []Pass {
	type key struct{ team, conv, thread string }
	index := map[key]int{}
	var out []Pass
	for _, c := range changes {
		k := key{c.TeamID, c.ConversationID, c.ThreadTS}
		i, ok := index[k]
		if !ok {
			i = len(out)
			index[k] = i
			out = append(out, Pass{TeamID: c.TeamID, ConversationID: c.ConversationID, ThreadTS: c.ThreadTS})
		}
		p := &out[i]
		if !slices.Contains(p.Ops, c.Op) {
			p.Ops = append(p.Ops, c.Op)
		}
		if c.TS != "" && !slices.Contains(p.TS, c.TS) {
			p.TS = append(p.TS, c.TS)
		}
		p.IDs = append(p.IDs, c.ID)
	}
	return out
}
