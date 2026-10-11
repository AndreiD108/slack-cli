package search

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// chunk is a candidate's metadata and member messages.
type chunk struct {
	ID           int64
	Conversation string
	Container    string // thread | timeline
	ThreadTS     string
	Hash         string
	Members      []string // ts, oldest first
}

// validate keeps the hits whose chunk is current and in scope: every
// member message is stored, undeleted, at the revision the chunk was built
// from, and the conversation's tier now is the tier the hit was found in
// and passes the plan's filters. The index lags the store, so its own
// columns are not trusted for either. Snapshot metadata is cached in chunks,
// including missing and stale candidates. Chunks and revisions are read through db,
// the snapshot retrieval used; conversations are read as they are now.
func (s *Searcher) validate(ctx context.Context, db index.Querier, team string, p plan, tiers []store.Tier,
	hits []Hit, chunks map[int64]chunk, convs map[string]store.Conversation,
) ([]Hit, error) {
	var missing []any
	for _, h := range hits {
		if _, ok := chunks[h.ChunkID]; !ok {
			missing = append(missing, h.ChunkID)
			chunks[h.ChunkID] = chunk{} // cache missing and stale candidates too
		}
	}
	for ids := range slices.Chunk(missing, inBatch) {
		if err := loadChunks(ctx, db, team, ids, chunks); err != nil {
			return nil, err
		}
	}
	var want []string
	for _, h := range hits {
		c := chunks[h.ChunkID]
		if c.ID == 0 {
			continue
		}
		if _, ok := convs[c.Conversation]; !ok && !slices.Contains(want, c.Conversation) {
			want = append(want, c.Conversation)
		}
	}
	for batch := range slices.Chunk(want, inBatch) {
		rows, err := s.Reads.Store.Conversations(ctx, team, store.ConversationFilter{IDs: batch})
		if err != nil {
			return nil, err
		}
		for _, c := range rows {
			convs[c.ID] = c
		}
	}
	var out []Hit
	for _, h := range hits {
		c := chunks[h.ChunkID]
		if c.ID == 0 {
			continue
		}
		if h.Hash != "" && h.Hash != c.Hash {
			continue
		}
		conv, ok := convs[c.Conversation]
		if !ok || !slices.Contains(tiers, conv.Tier()) || !p.allows(conv) {
			continue
		}
		out = append(out, h)
	}
	return out, nil
}

// inBatch bounds the ids bound in one IN list, far below SQLite's limit on
// query parameters.
const inBatch = 500

// loadChunks adds to out the chunks among ids whose member messages all
// still have the revision recorded at build time.
func loadChunks(ctx context.Context, db index.Querier, team string, ids []any, out map[int64]chunk) error {
	in := "(?" + strings.Repeat(", ?", len(ids)-1) + ")"
	// NOT INDEXED leaves the integer primary key available and prevents a scan
	// of the team's time index when SQLite has no planner statistics.
	rows, err := db.QueryContext(ctx, `SELECT id, conversation_id, container, COALESCE(thread_ts, ''), hash
		FROM chunks NOT INDEXED WHERE team_id = ? AND id IN `+in, append([]any{team}, ids...)...)
	if err != nil {
		return fmt.Errorf("read search candidates: %w", err)
	}
	batch := map[int64]chunk{}
	for rows.Next() {
		var c chunk
		if err := rows.Scan(&c.ID, &c.Conversation, &c.Container, &c.ThreadTS, &c.Hash); err != nil {
			_ = rows.Close()
			return fmt.Errorf("read search candidates: %w", err)
		}
		batch[c.ID] = c
	}
	_ = rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read search candidates: %w", err)
	}
	rows, err = db.QueryContext(ctx, `SELECT cm.chunk_id, cm.ts,
			m.ts IS NULL OR m.deleted = 1 OR m.revision <> cm.revision
		FROM chunk_messages cm LEFT JOIN messages m
			ON m.team_id = cm.team_id AND m.conversation_id = cm.conversation_id AND m.ts = cm.ts
		WHERE cm.chunk_id IN `+in+` ORDER BY cm.chunk_id, cm.ts`, ids...)
	if err != nil {
		return fmt.Errorf("read search candidate messages: %w", err)
	}
	defer func() { _ = rows.Close() }()
	stale := map[int64]bool{}
	for rows.Next() {
		var id int64
		var ts string
		var changed bool
		if err := rows.Scan(&id, &ts, &changed); err != nil {
			return fmt.Errorf("read search candidate messages: %w", err)
		}
		if c, ok := batch[id]; ok {
			c.Members = append(c.Members, ts)
			batch[id] = c
		}
		stale[id] = stale[id] || changed
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("read search candidate messages: %w", err)
	}
	for id, c := range batch {
		if !stale[id] && len(c.Members) > 0 {
			out[id] = c
		}
	}
	return nil
}
