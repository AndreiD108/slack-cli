package index

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/search/chunker"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	containerThread   = "thread"
	containerTimeline = "timeline"
)

// built is one chunk ready to store.
type built struct {
	container string
	key       string // thread ts, or the timeline seed's ts
	threadTS  string // "" for a timeline chunk
	chunk     chunker.Chunk
	members   []member
	users     []string // distinct, sorted
}

type member struct {
	ts       string
	revision int64
}

func newBuilt(container, key, threadTS string, c chunker.Chunk, msgs []message) built {
	b := built{container: container, key: key, threadTS: threadTS, chunk: c}
	for _, i := range c.Members {
		b.members = append(b.members, member{ts: msgs[i].TS, revision: msgs[i].revision})
		b.users = append(b.users, msgs[i].users...)
	}
	slices.Sort(b.users)
	b.users = slices.Compact(b.users)
	return b
}

// conversation is what chunk rows copy from the conversation at write time.
type conversation struct {
	kind store.Kind
	tier store.Tier
}

// writer is one pass's write transaction.
type writer struct {
	tx         *store.Tx
	team, conv string
	now        time.Time
	quiet      bool // a rebuild: the workspace's reset row covers the backlog
}

func (w *writer) exec(q string, args ...any) error {
	_, err := w.tx.SQL().ExecContext(w.tx.Context(), q, args...)
	return err
}

// conversation reads the kind and tier; ok is false when the row is gone.
func (w *writer) conversation() (conversation, bool, error) {
	c, err := w.tx.Conversation(w.team, w.conv)
	if errors.Is(err, store.ErrNotFound) {
		return conversation{}, false, nil
	}
	if err != nil {
		return conversation{}, false, err
	}
	return conversation{kind: c.Kind, tier: c.Tier()}, true, nil
}

func (w *writer) backlog(chunkID int64, hash, op string) error {
	if w.quiet {
		return nil
	}
	var h any
	if op == "add" {
		h = hash
	}
	if err := w.exec(`INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at) VALUES (?, ?, ?, ?, ?)`,
		w.team, chunkID, h, op, w.now.UnixMilli()); err != nil {
		return fmt.Errorf("enqueue %s of chunk %d: %w", op, chunkID, err)
	}
	return nil
}

type stored struct {
	id   int64
	hash string
	tier string
}

type identity struct {
	container, key string
	ordinal        int
}

// replace makes the chunks matching where (a condition on chunks' columns)
// exactly rows: unchanged ids stay, changed ones are updated, missing ones
// are deleted. Changed and new ids queue as add, deleted ids as remove.
// Monitoring chunks are never added: one that just entered the tier queues
// a remove instead, so its vector goes.
func (w *writer) replace(c conversation, where string, args []any, rows []built) error {
	q := `SELECT id, container, container_key, ordinal, hash, tier FROM chunks
		WHERE team_id = ? AND conversation_id = ? AND ` + where
	res, err := w.tx.SQL().QueryContext(w.tx.Context(), q, append([]any{w.team, w.conv}, args...)...)
	if err != nil {
		return fmt.Errorf("read chunks of %s: %w", w.conv, err)
	}
	old := map[identity]stored{}
	for res.Next() {
		var id identity
		var s stored
		if err := res.Scan(&s.id, &id.container, &id.key, &id.ordinal, &s.hash, &s.tier); err != nil {
			_ = res.Close()
			return fmt.Errorf("read chunks of %s: %w", w.conv, err)
		}
		old[id] = s
	}
	if err := res.Close(); err != nil {
		return fmt.Errorf("read chunks of %s: %w", w.conv, err)
	}
	for _, b := range rows {
		id := identity{b.container, b.key, b.chunk.Ordinal}
		prev, ok := old[id]
		delete(old, id)
		chunkID, err := w.upsert(c, b, prev, ok)
		if err != nil {
			return err
		}
		switch {
		case c.tier == store.TierMonitoring:
			if ok && prev.tier != string(store.TierMonitoring) {
				if err := w.backlog(chunkID, "", "remove"); err != nil {
					return err
				}
			}
		case !ok || prev.hash != b.chunk.Hash || prev.tier != string(c.tier):
			if err := w.backlog(chunkID, b.chunk.Hash, "add"); err != nil {
				return err
			}
		}
	}
	for _, s := range old {
		if err := w.exec("DELETE FROM chunks WHERE id = ?", s.id); err != nil {
			return fmt.Errorf("delete chunk %d: %w", s.id, err)
		}
		if err := w.backlog(s.id, "", "remove"); err != nil {
			return err
		}
	}
	return nil
}

func (w *writer) upsert(c conversation, b built, prev stored, exists bool) (int64, error) {
	authors, err := json.Marshal(append([]string{}, b.chunk.Authors...))
	if err != nil {
		return 0, err
	}
	var threadTS any
	if b.threadTS != "" {
		threadTS = b.threadTS
	}
	id := prev.id
	if exists {
		err = w.exec(`UPDATE chunks SET conversation_kind = ?, tier = ?, thread_ts = ?, ts_min = ?, ts_max = ?,
			author_ids = ?, text = ?, token_count = ?, hash = ? WHERE id = ?`,
			string(c.kind), string(c.tier), threadTS, b.chunk.TSMin, b.chunk.TSMax, string(authors),
			b.chunk.Text, b.chunk.Tokens, b.chunk.Hash, id)
		if err == nil {
			err = w.exec("DELETE FROM chunk_messages WHERE chunk_id = ?", id)
		}
		if err == nil {
			err = w.exec("DELETE FROM chunk_users WHERE chunk_id = ?", id)
		}
	} else {
		err = w.tx.SQL().QueryRowContext(w.tx.Context(), `INSERT INTO chunks (team_id, conversation_id, container,
			container_key, ordinal, conversation_kind, tier, thread_ts, ts_min, ts_max, author_ids, text, token_count, hash)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) RETURNING id`,
			w.team, w.conv, b.container, b.key, b.chunk.Ordinal, string(c.kind), string(c.tier), threadTS,
			b.chunk.TSMin, b.chunk.TSMax, string(authors), b.chunk.Text, b.chunk.Tokens, b.chunk.Hash).Scan(&id)
	}
	if err != nil {
		return 0, fmt.Errorf("write chunk %s/%s/%s#%d: %w", w.conv, b.container, b.key, b.chunk.Ordinal, err)
	}
	for _, m := range b.members {
		if err := w.exec(`INSERT INTO chunk_messages (chunk_id, team_id, conversation_id, ts, revision)
			VALUES (?, ?, ?, ?, ?)`, id, w.team, w.conv, m.ts, m.revision); err != nil {
			return 0, fmt.Errorf("write chunk %d members: %w", id, err)
		}
	}
	for _, u := range b.users {
		if err := w.exec(`INSERT INTO chunk_users (chunk_id, team_id, user_id) VALUES (?, ?, ?)`,
			id, w.team, u); err != nil {
			return 0, fmt.Errorf("write chunk %d users: %w", id, err)
		}
	}
	return id, nil
}

// moveTier moves the conversation's chunks to its current tier and kind,
// and queues each moved chunk so the vector copy follows: an add, or a
// remove when the chunks entered the monitoring tier.
func (w *writer) moveTier(c conversation) error {
	rows, err := w.tx.SQL().QueryContext(w.tx.Context(), `UPDATE chunks SET tier = ?, conversation_kind = ?
		WHERE team_id = ? AND conversation_id = ? AND (tier <> ?1 OR conversation_kind <> ?2) RETURNING id, hash`,
		string(c.tier), string(c.kind), w.team, w.conv)
	if err != nil {
		return fmt.Errorf("move chunks of %s to %s: %w", w.conv, c.tier, err)
	}
	type moved struct {
		id   int64
		hash string
	}
	var all []moved
	for rows.Next() {
		var m moved
		if err := rows.Scan(&m.id, &m.hash); err != nil {
			_ = rows.Close()
			return fmt.Errorf("move chunks of %s: %w", w.conv, err)
		}
		all = append(all, m)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("move chunks of %s: %w", w.conv, err)
	}
	op := "add"
	if c.tier == store.TierMonitoring {
		op = "remove"
	}
	for _, m := range all {
		if err := w.backlog(m.id, m.hash, op); err != nil {
			return err
		}
	}
	return nil
}

// noteVersion records that the team's chunks follow this chunker.
func (w *writer) noteVersion() error {
	if err := w.exec(`INSERT INTO chunker_versions (team_id, version) VALUES (?, ?) ON CONFLICT DO NOTHING`,
		w.team, chunker.Version); err != nil {
		return fmt.Errorf("record chunker version: %w", err)
	}
	return nil
}
