package store

import (
	"context"
	"errors"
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
	OpUser    Op = "user"    // a user's names changed; ConversationID is ""
)

// Change is one pending_changes row.
type Change struct {
	ID             int64
	TeamID         string
	ConversationID string
	ThreadTS       string // "" for a top-level message or a conversation-wide op
	TS             string // "" for a conversation-wide op
	UserID         string // set only for OpUser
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

func (t *Tx) enqueueUser(team, user string) error {
	if _, err := t.exec(`INSERT INTO pending_changes (team_id, conversation_id, user_id, op, enqueued_at)
		VALUES (?, '', ?, ?, ?)`, team, user, string(OpUser), t.now.UnixMilli()); err != nil {
		return fmt.Errorf("enqueue user change: %w", err)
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
	rows, err := s.reader.QueryContext(ctx, `SELECT id, team_id, conversation_id, COALESCE(thread_ts, ''), COALESCE(ts, ''),
		COALESCE(user_id, ''), op, enqueued_at
		FROM pending_changes ORDER BY id LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("read pending changes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []Change
	for rows.Next() {
		var c Change
		var at int64
		if err := rows.Scan(&c.ID, &c.TeamID, &c.ConversationID, &c.ThreadTS, &c.TS, &c.UserID, &c.Op, &at); err != nil {
			return nil, fmt.Errorf("read pending changes: %w", err)
		}
		c.EnqueuedAt = time.UnixMilli(at)
		out = append(out, c)
	}
	return out, rows.Err()
}

// ErrChangesGone means some acked changes were no longer queued: a purge
// removed their team. Roll back the derived write.
var ErrChangesGone = errors.New("pending changes already removed")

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
	res, err := t.exec(q, args...)
	if err != nil {
		return fmt.Errorf("ack pending changes: %w", err)
	}
	if n, err := res.RowsAffected(); err != nil {
		return fmt.Errorf("ack pending changes: %w", err)
	} else if n != int64(len(ids)) {
		return ErrChangesGone
	}
	return nil
}

// RequireChanges fails with ErrChangesGone unless every id is still queued.
// A consumer splitting changes over several transactions calls it in each
// one that does not ack them.
func (t *Tx) RequireChanges(ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	var n int
	if err := t.queryRow("SELECT COUNT(*) FROM pending_changes WHERE id IN (?"+strings.Repeat(", ?", len(ids)-1)+")",
		args...).Scan(&n); err != nil {
		return fmt.Errorf("read pending changes: %w", err)
	}
	if n != len(ids) {
		return ErrChangesGone
	}
	return nil
}

// Pass is one container's share of a drained batch: a thread (ThreadTS set),
// a conversation's timeline and conversation-wide ops (ThreadTS ""), or a
// team's user changes (ConversationID "").
type Pass struct {
	TeamID         string
	ConversationID string
	ThreadTS       string
	Ops            []Op     // distinct, in first-seen order
	TS             []string // distinct message timestamps, in first-seen order
	Users          []string // distinct user ids of OpUser changes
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
		if c.UserID != "" && !slices.Contains(p.Users, c.UserID) {
			p.Users = append(p.Users, c.UserID)
		}
		p.IDs = append(p.IDs, c.ID)
	}
	return out
}
