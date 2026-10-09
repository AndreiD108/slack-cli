package vector

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/store"
)

// source reads the store side: the embed backlog (whose one consumer is
// the worker) and the chunk rows vectors are built from. Monitoring chunks
// are never embedded: to the vector side they do not exist, so a chunk that
// moved into that tier loses its vector on sync or reset.
type source struct {
	store *store.Store
}

// backlogRow is one embed_backlog row. Team "" on a reset means every team.
type backlogRow struct {
	ID      int64
	Team    string
	ChunkID int64
	Op      string // add | remove | reset
}

// chunkRow is a chunk as the vector row copies it.
type chunkRow struct {
	ID   int64
	Hash string
	Text string
	Meta Meta
}

func (s *source) backlog(ctx context.Context, n int) ([]backlogRow, error) {
	rows, err := s.store.Reader().QueryContext(ctx, `SELECT id, COALESCE(team_id, ''), COALESCE(chunk_id, 0), op
		FROM embed_backlog ORDER BY id LIMIT ?`, n)
	if err != nil {
		return nil, fmt.Errorf("read embed backlog: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []backlogRow
	for rows.Next() {
		var r backlogRow
		if err := rows.Scan(&r.ID, &r.Team, &r.ChunkID, &r.Op); err != nil {
			return nil, fmt.Errorf("read embed backlog: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// rebuilding reports whether the index still has rebuild passes queued in
// the reset's scope. Rebuild passes queue no backlog rows: the reset
// stands for them, so it waits until they are done.
func (s *source) rebuilding(ctx context.Context, team string) (bool, error) {
	var busy bool
	err := s.store.Reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM pending_changes
		WHERE op = 'rebuild' AND (?1 = '' OR team_id = ?1))`, team).Scan(&busy)
	if err != nil {
		return false, fmt.Errorf("read pending rebuilds: %w", err)
	}
	return busy, nil
}

// depth is the backlog size and whether the index has queued work.
func (s *source) depth(ctx context.Context) (int64, bool, error) {
	var n int64
	var pending bool
	err := s.store.Reader().QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM embed_backlog),
		EXISTS (SELECT 1 FROM pending_changes)`).Scan(&n, &pending)
	if err != nil {
		return 0, false, fmt.Errorf("read embed backlog: %w", err)
	}
	return n, pending, nil
}

// resetsAll reports whether a reset of every team is still queued.
func (s *source) resetsAll(ctx context.Context) (bool, error) {
	var queued bool
	err := s.store.Reader().QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM embed_backlog
		WHERE op = 'reset' AND team_id IS NULL)`).Scan(&queued)
	if err != nil {
		return false, fmt.Errorf("read embed backlog: %w", err)
	}
	return queued, nil
}

// chunks reads the embeddable chunks among ids.
func (s *source) chunks(ctx context.Context, ids []int64) (map[int64]chunkRow, error) {
	out := map[int64]chunkRow{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.Reader().QueryContext(ctx, `SELECT id, hash, text, team_id, conversation_id,
			conversation_kind, tier, author_ids, ts_min, ts_max
		FROM chunks WHERE id IN `+in(len(ids))+" AND "+embeddable, anys(ids)...)
	if err != nil {
		return nil, fmt.Errorf("read chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var c chunkRow
		var authors string
		if err := rows.Scan(&c.ID, &c.Hash, &c.Text, &c.Meta.Team, &c.Meta.Conversation, &c.Meta.Kind,
			&c.Meta.Tier, &authors, &c.Meta.TSMin, &c.Meta.TSMax); err != nil {
			return nil, fmt.Errorf("read chunks: %w", err)
		}
		if err := json.Unmarshal([]byte(authors), &c.Meta.Authors); err != nil {
			return nil, fmt.Errorf("read chunk %d authors: %w", c.ID, err)
		}
		if c.Meta.Authors == nil {
			c.Meta.Authors = []string{}
		}
		out[c.ID] = c
	}
	return out, rows.Err()
}

// chunkPage lists embeddable chunk ids after after, ascending; team "" is
// every team.
func (s *source) chunkPage(ctx context.Context, team string, after int64, n int) ([]int64, error) {
	rows, err := s.store.Reader().QueryContext(ctx, `SELECT id FROM chunks
		WHERE (?1 = '' OR team_id = ?1) AND id > ?2 AND `+embeddable+` ORDER BY id LIMIT ?3`, team, after, n)
	if err != nil {
		return nil, fmt.Errorf("list chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("list chunks: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// existing returns which of ids are embeddable chunks now.
func (s *source) existing(ctx context.Context, ids []int64) (map[int64]bool, error) {
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := s.store.Reader().QueryContext(ctx, "SELECT id FROM chunks WHERE id IN "+in(len(ids))+" AND "+embeddable,
		anys(ids)...)
	if err != nil {
		return nil, fmt.Errorf("read chunks: %w", err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("read chunks: %w", err)
		}
		out[id] = true
	}
	return out, rows.Err()
}

// ack deletes processed backlog rows.
func (s *source) ack(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	return s.store.Write(ctx, func(tx *store.Tx) error {
		if _, err := tx.SQL().ExecContext(ctx, "DELETE FROM embed_backlog WHERE id IN "+in(len(ids)), anys(ids)...); err != nil {
			return fmt.Errorf("ack embed backlog: %w", err)
		}
		return nil
	})
}

// enqueueResetAll queues a reset of every team's vectors.
func (s *source) enqueueResetAll(ctx context.Context) error {
	return s.store.Write(ctx, func(tx *store.Tx) error {
		if _, err := tx.SQL().ExecContext(ctx, `INSERT INTO embed_backlog (team_id, op, enqueued_at)
			VALUES (NULL, 'reset', ?)`, tx.Now().UnixMilli()); err != nil {
			return fmt.Errorf("queue vector reset: %w", err)
		}
		return nil
	})
}

func (s *source) archive(ctx context.Context) (string, error) { return s.store.ArchiveID(ctx) }

// embeddable selects the chunks the vector index holds.
const embeddable = "tier <> '" + string(store.TierMonitoring) + "'"

func in(n int) string { return "(?" + strings.Repeat(", ?", n-1) + ")" }

func anys(ids []int64) []any {
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out
}
