package vector

import (
	"context"
	"io"
	"log/slog"
	"maps"
	"slices"
	"sort"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/search/embed/embedtest"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// memIndex is an in-memory index with pgIndex's semantics.
type memIndex struct {
	mu        sync.Mutex
	gen       int
	changed   bool
	sentinels []sentinel
	rows      map[int64]memRow
	applies   int
	fail      error // every index call fails with it while set
}

type memRow struct {
	stored
	vec []float32
}

func newMemIndex() *memIndex { return &memIndex{rows: map[int64]memRow{}} }

func (m *memIndex) Close() {}

func (m *memIndex) EnsureDimensions(context.Context, int) error { return nil }

func (m *memIndex) Generation(context.Context) (int, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return 0, false, m.fail
	}
	return m.gen, m.changed, nil
}

func (m *memIndex) Sentinels(_ context.Context, gen int) ([]sentinel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	if gen != m.gen {
		return nil, nil
	}
	return slices.Clone(m.sentinels), nil
}

func (m *memIndex) Advance(_ context.Context, gen int, s []sentinel, changed bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.gen, m.sentinels, m.changed = gen, slices.Clone(s), changed
	clear(m.rows)
	return nil
}

func (m *memIndex) ClearChanged(context.Context) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	m.changed = false
	return nil
}

func (m *memIndex) Stored(_ context.Context, ids []int64) (map[int64]stored, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	out := map[int64]stored{}
	for _, id := range ids {
		if r, ok := m.rows[id]; ok {
			out[id] = r.stored
		}
	}
	return out, nil
}

func (m *memIndex) Reusable(_ context.Context, gen int, hashes []string) (map[string]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	out := map[string]int64{}
	for _, id := range slices.Sorted(maps.Keys(m.rows)) {
		r := m.rows[id]
		if _, seen := out[r.Hash]; !seen && r.Gen == gen && slices.Contains(hashes, r.Hash) {
			out[r.Hash] = id
		}
	}
	return out, nil
}

func (m *memIndex) Apply(_ context.Context, gen int, puts []put, deletes []int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return m.fail
	}
	if gen != m.gen {
		return errGenerationMoved{}
	}
	m.applies++
	next := maps.Clone(m.rows)
	for _, copies := range []bool{true, false} {
		for _, u := range puts {
			if (u.Vector == nil) != copies {
				continue
			}
			vec := u.Vector
			if copies {
				src, ok := m.rows[u.From]
				if !ok || src.Gen != gen {
					return errGenerationMoved{}
				}
				vec = src.vec
			}
			next[u.ChunkID] = memRow{stored: stored{Hash: u.Hash, Gen: gen, Meta: u.Meta}, vec: vec}
		}
	}
	for _, id := range deletes {
		delete(next, id)
	}
	m.rows = next
	return nil
}

func (m *memIndex) Page(_ context.Context, team string, after int64, n int) ([]int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	var out []int64
	for _, id := range slices.Sorted(maps.Keys(m.rows)) {
		if id > after && (team == "" || m.rows[id].Meta.Team == team) && len(out) < n {
			out = append(out, id)
		}
	}
	return out, nil
}

func (m *memIndex) Dense(_ context.Context, gen int, q Query, vec []float32) ([]Hit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.fail != nil {
		return nil, m.fail
	}
	var hits []Hit
	for id, r := range m.rows {
		if r.Gen != gen || r.Meta.Team != q.TeamID || !slices.Contains(q.Tiers, r.Meta.Tier) {
			continue
		}
		hits = append(hits, Hit{ChunkID: id, Hash: r.Hash, Tier: r.Meta.Tier, Distance: 1 - cosine(vec, r.vec)})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].Distance < hits[j].Distance })
	return hits[:min(len(hits), q.Limit)], nil
}

func (m *memIndex) row(id int64) (memRow, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.rows[id]
	return r, ok
}

func (m *memIndex) size() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.rows)
}

// fixture is an addon over a temp store, a fake embedder, and a memIndex.
type fixture struct {
	t     *testing.T
	st    *store.Store
	fake  *embedtest.Fake
	mem   *memIndex
	addon *Addon
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, fake: embedtest.Start(t), mem: newMemIndex()}
	f.addon = f.newAddon()
	return f
}

// newAddon is a fresh addon over the same store, embedder, and index: a
// daemon restart.
func (f *fixture) newAddon() *Addon {
	a := New(config.Vector{DSN: "postgres://unused", EmbedSocket: f.fake.Socket}, f.st,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	a.open = func(context.Context, string) (index, error) { return f.mem, nil }
	return a
}

// settle steps the addon until it is idle; it fails on a step error.
func (f *fixture) settle() {
	f.t.Helper()
	for range 100 {
		idle, err := f.addon.step(f.t.Context())
		require.NoError(f.t, err)
		if idle {
			return
		}
	}
	f.t.Fatal("addon never went idle")
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	require.NoError(f.t, f.st.Write(f.t.Context(), func(tx *store.Tx) error {
		_, err := tx.SQL().ExecContext(tx.Context(), q, args...)
		return err
	}))
}

// chunk writes a chunk row and its add backlog row, and returns its id.
func (f *fixture) chunk(team, conv, tier, text, hash string) int64 {
	f.t.Helper()
	var id int64
	require.NoError(f.t, f.st.Write(f.t.Context(), func(tx *store.Tx) error {
		err := tx.SQL().QueryRowContext(tx.Context(), `INSERT INTO chunks (team_id, conversation_id, container,
				container_key, ordinal, conversation_kind, tier, ts_min, ts_max, author_ids, text, token_count, hash)
			VALUES (?, ?, 'timeline', ?, 0, 'channel', ?, '1.000000', '2.000000', '["U1"]', ?, 1, ?) RETURNING id`,
			team, conv, hash+text, tier, text, hash).Scan(&id)
		if err != nil {
			return err
		}
		_, err = tx.SQL().ExecContext(tx.Context(), `INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at)
			VALUES (?, ?, ?, 'add', 0)`, team, id, hash)
		return err
	}))
	return id
}

// edit rewrites a chunk's text and hash and queues its add.
func (f *fixture) edit(id int64, text, hash string) {
	f.t.Helper()
	f.exec("UPDATE chunks SET text = ?, hash = ? WHERE id = ?", text, hash, id)
	f.exec(`INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at)
		SELECT team_id, id, hash, 'add', 0 FROM chunks WHERE id = ?`, id)
}

// remove deletes a chunk and queues its remove.
func (f *fixture) remove(id int64) {
	f.t.Helper()
	f.exec("DELETE FROM chunks WHERE id = ?", id)
	f.exec(`INSERT INTO embed_backlog (team_id, chunk_id, op, enqueued_at) VALUES ('T1', ?, 'remove', 0)`, id)
}

func (f *fixture) backlog() int64 {
	f.t.Helper()
	n, _, err := f.addon.src.depth(f.t.Context())
	require.NoError(f.t, err)
	return n
}
