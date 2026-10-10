//go:build integration

package vector

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/vector/pgtest"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestMain(m *testing.M) { pgtest.Main(m) }

// newPGFixture is a fixture whose addon writes to a fresh Postgres database.
func newPGFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	dsn := pgtest.DSN(t)
	f.addon.open = func(ctx context.Context, archive string) (index, error) {
		return openPG(ctx, dsn, archive)
	}
	return f
}

func (f *fixture) pg() *pgIndex {
	f.t.Helper()
	idx, ok := f.addon.index().(*pgIndex)
	require.True(f.t, ok, "the addon has connected to Postgres")
	return idx
}

type pgRow struct {
	Hash, Embedding string
	Gen             int
}

func (f *fixture) pgRows() map[int64]pgRow {
	f.t.Helper()
	rows, err := f.pg().pool.Query(f.t.Context(), `SELECT chunk_id, hash, generation, embedding::text
		FROM chunk_vectors WHERE archive = $1`, f.pg().archive)
	require.NoError(f.t, err)
	defer rows.Close()
	out := map[int64]pgRow{}
	for rows.Next() {
		var id int64
		var r pgRow
		require.NoError(f.t, rows.Scan(&id, &r.Hash, &r.Gen, &r.Embedding))
		out[id] = r
	}
	require.NoError(f.t, rows.Err())
	return out
}

// chunkMeta writes a chunk with its filter metadata and its add backlog row.
func (f *fixture) chunkMeta(team, conv, kind, tier, authors, tsMin, tsMax, text string) int64 {
	f.t.Helper()
	var id int64
	require.NoError(f.t, f.st.Write(f.t.Context(), func(tx *store.Tx) error {
		err := tx.SQL().QueryRowContext(tx.Context(), `INSERT INTO chunks (team_id, conversation_id, container,
				container_key, ordinal, conversation_kind, tier, ts_min, ts_max, author_ids, text, token_count, hash)
			VALUES (?, ?, 'timeline', ?, 0, ?, ?, ?, ?, ?, ?, 1, ?) RETURNING id`,
			team, conv, tsMin, kind, tier, tsMin, tsMax, authors, text, "h-"+text).Scan(&id)
		if err != nil {
			return err
		}
		_, err = tx.SQL().ExecContext(tx.Context(), `INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at)
			VALUES (?, ?, ?, 'add', 0)`, team, id, "h-"+text)
		return err
	}))
	return id
}

func TestPGBootstrapIsIdempotent(t *testing.T) {
	dsn := pgtest.DSN(t)
	for range 2 {
		idx, err := openPG(t.Context(), dsn, "archive-a")
		require.NoError(t, err)
		var version string
		require.NoError(t, idx.(*pgIndex).pool.QueryRow(t.Context(),
			`SELECT extversion FROM pg_extension WHERE extname = 'vector'`).Scan(&version))
		assert.True(t, atLeast(version, minPGVector), version)
		idx.Close()
	}
}

func TestPGConnectionFailures(t *testing.T) {
	_, err := openPG(t.Context(), pgtest.MissingDSN(t), "a")
	var u *Unavailable
	require.ErrorAs(t, err, &u)
	assert.Equal(t, wire.SemanticDatabaseMissing, u.Reason)
	assert.Contains(t, u.Message, "CREATE DATABASE absent")

	_, err = openPG(t.Context(), "postgres://user:hunter2secret@127.0.0.1:1/db?connect_timeout=2", "a")
	require.ErrorAs(t, err, &u)
	assert.Equal(t, wire.SemanticDatabaseUnavailable, u.Reason)
	assert.NotContains(t, u.Message, "hunter2secret")

	f := newFixture(t)
	missing := pgtest.MissingDSN(t)
	f.addon.open = func(ctx context.Context, archive string) (index, error) {
		return openPG(ctx, missing, archive)
	}
	_, err = f.addon.step(t.Context())
	require.Error(t, err)
	h := f.addon.Health(t.Context())
	assert.Equal(t, wire.VectorDegraded, h.State)
	assert.Equal(t, wire.SemanticDatabaseMissing, h.Reason)
}

func TestPGDrainEditRemove(t *testing.T) {
	f := newPGFixture(t)
	a := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	b := f.chunk("T1", "C2", "joined", "deploy the release", "h1")
	c := f.chunk("T1", "C1", "joined", "lunch at noon", "h2")
	f.settle()
	rows := f.pgRows()
	require.Len(t, rows, 3)
	assert.Equal(t, rows[a].Embedding, rows[b].Embedding, "one hash, one embedding")
	assert.Equal(t, 1, rows[a].Gen)

	f.edit(a, "deploy postponed", "h3")
	f.remove(c)
	f.settle()
	rows = f.pgRows()
	require.Len(t, rows, 2)
	assert.Equal(t, "h3", rows[a].Hash)
	assert.NotEqual(t, rows[b].Embedding, rows[a].Embedding, "the edited chunk was re-embedded")
	assert.Equal(t, "h1", rows[b].Hash, "the copy's source keeps its vector")
	assert.Zero(t, f.backlog())
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
}

func TestPGDenseFilters(t *testing.T) {
	f := newPGFixture(t)
	a := f.chunkMeta("T1", "C1", "channel", "joined", `["U1"]`, "1.000000", "2.000000", "deploy the release")
	b := f.chunkMeta("T1", "C2", "channel", "unjoined", `["U2"]`, "3.000000", "4.000000", "deploy notes")
	c := f.chunkMeta("T1", "P1", "private", "joined", `["U2","U3"]`, "5.000000", "6.000000", "deploy plan")
	d := f.chunkMeta("T1", "D1", "dm", "joined", `["U3"]`, "7.000000", "8.000000", "deploy tomorrow")
	e := f.chunkMeta("T2", "C1", "channel", "joined", `["U1"]`, "1.000000", "2.000000", "deploy again")
	f.settle()

	both := []string{"joined", "unjoined"}
	for _, tc := range []struct {
		name string
		q    Query
		want []int64
	}{
		{"joined tier", Query{Tiers: []string{"joined"}}, []int64{a, c, d}},
		{"both tiers", Query{Tiers: both}, []int64{a, b, c, d}},
		{"conversations", Query{Tiers: both, Conversations: []string{"P1", "C2"}}, []int64{b, c}},
		{"kind", Query{Tiers: both, Kinds: []string{"dm"}}, []int64{d}},
		{"author", Query{Tiers: both, Authors: []string{"U2"}}, []int64{b, c}},
		{"since", Query{Tiers: both, Since: "5.000000"}, []int64{c, d}},
		{"until", Query{Tiers: both, Until: "4.000000"}, []int64{a, b}},
		{"other team", Query{TeamID: "T2", Tiers: both}, []int64{e}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.q.Text, tc.q.Limit = "deploy", 10
			if tc.q.TeamID == "" {
				tc.q.TeamID = "T1"
			}
			res, err := f.addon.Dense(t.Context(), tc.q)
			require.NoError(t, err)
			var got []int64
			for _, h := range res.Hits {
				got = append(got, h.ChunkID)
			}
			assert.ElementsMatch(t, tc.want, got)
		})
	}

	res, err := f.addon.Dense(t.Context(), Query{TeamID: "T1", Text: "deploy the release", Tiers: both, Limit: 2})
	require.NoError(t, err)
	require.Len(t, res.Hits, 2)
	assert.Equal(t, a, res.Hits[0].ChunkID, "nearest first")
	assert.Equal(t, "h-deploy the release", res.Hits[0].Hash)
}

func TestPGEmbedderSwap(t *testing.T) {
	f := newPGFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	before := f.pgRows()[id]
	vec, err := f.addon.embed.Query(t.Context(), "deploy")
	require.NoError(t, err)
	hits, err := f.pg().Dense(t.Context(), 2, Query{TeamID: "T1", Tiers: []string{"joined"}, Limit: 10}, vec)
	require.NoError(t, err)
	assert.Empty(t, hits, "the dense query reads only its generation")

	f.fake.Stop()
	require.Error(t, f.addon.embed.Ready(t.Context()))
	f.fake.SetSeed(7)
	f.fake.Restart(t)
	require.NoError(t, f.addon.embed.Ready(t.Context()))
	f.settle()

	gen, changed, err := f.pg().Generation(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 2, gen)
	assert.False(t, changed, "the reset drained")
	old, err := f.pg().Sentinels(t.Context(), 1)
	require.NoError(t, err)
	assert.Empty(t, old)
	stored, err := f.pg().Sentinels(t.Context(), 2)
	require.NoError(t, err)
	fresh, _, ok, err := f.addon.embedSentinels(t.Context())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, matches(stored, fresh), "sentinels of the new embedder stored")
	after := f.pgRows()[id]
	assert.Equal(t, 2, after.Gen)
	assert.NotEqual(t, before.Embedding, after.Embedding)
}

func TestPGStaleWriteRefused(t *testing.T) {
	f := newPGFixture(t)
	f.settle()
	err := f.pg().Apply(t.Context(), 9, []put{{ChunkID: 1, Hash: "h", Vector: make([]float32, 1024)}}, nil)
	require.ErrorAs(t, err, &errGenerationMoved{})
	assert.Empty(t, f.pgRows())
}

// Two chunks that trade texts copy each other's vectors in one batch; every
// copy must read its source as it was before the batch.
func TestPGHashExchange(t *testing.T) {
	f := newPGFixture(t)
	a := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	b := f.chunk("T1", "C1", "joined", "lunch at noon", "h2")
	f.settle()
	before := f.pgRows()
	require.NotEqual(t, before[a].Embedding, before[b].Embedding)
	_, embedded := f.fake.Calls()

	f.edit(a, "lunch at noon", "h2")
	f.edit(b, "deploy the release", "h1")
	f.settle()
	after := f.pgRows()
	_, now := f.fake.Calls()
	assert.Equal(t, embedded, now, "both vectors were copied, none embedded")
	assert.Equal(t, before[b].Embedding, after[a].Embedding)
	assert.Equal(t, before[a].Embedding, after[b].Embedding)
	assert.Equal(t, "h2", after[a].Hash)
	assert.Equal(t, "h1", after[b].Hash)
}

func TestPGFaultReportedUntilRecovery(t *testing.T) {
	f := newPGFixture(t)
	f.settle()
	_, err := f.pg().pool.Exec(t.Context(), "ALTER TABLE chunk_vectors RENAME TO chunk_vectors_away")
	require.NoError(t, err)
	assert.Equal(t, wire.SemanticDatabaseUnavailable, denseReason(t, f.addon))
	assert.Equal(t, wire.SemanticDatabaseUnavailable, f.addon.Health(t.Context()).Reason)
	_, err = f.pg().pool.Exec(t.Context(), "ALTER TABLE chunk_vectors_away RENAME TO chunk_vectors")
	require.NoError(t, err)
	assert.Empty(t, denseReason(t, f.addon))
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
}
