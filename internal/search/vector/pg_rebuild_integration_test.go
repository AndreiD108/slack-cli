//go:build integration

package vector

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/embed"
	"github.com/AndreiD108/slack-cli/internal/search/vector/pgtest"
)

func (f *fixture) restartPG(dsn string) {
	f.t.Helper()
	if idx := f.addon.index(); idx != nil {
		idx.Close()
	}
	cfg := config.Vector{DSN: dsn, EmbedSocket: f.fake.Socket}
	f.addon = New(cfg, f.st, f.addon.log)
}

func TestPGDimensionChangeResumesBackfill(t *testing.T) {
	f := newFixture(t)
	dsn := pgtest.DSN(t)
	f.restartPG(dsn)
	t.Cleanup(func() {
		if idx := f.addon.index(); idx != nil {
			idx.Close()
		}
	})
	a := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	b := f.chunk("T2", "C2", "unjoined", "lunch at noon", "h2")
	f.settle()
	require.Zero(t, f.backlog())

	f.fake.SetDim(768)
	assert.Equal(t, wire.SemanticValidating, denseReason(t, f.addon), "live size change invalidates the gate without restart")
	f.exec(`INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at) VALUES ('T1', 'C1', 'rebuild', 0)`)
	f.settle()
	require.Empty(t, f.pgRows(), "advance deletes old vectors before backfill")
	assert.Equal(t, wire.SemanticEmbedderChanged, f.addon.Health(t.Context()).Reason)
	require.Positive(t, f.backlog(), "SQLite reset survives the generation change")

	f.exec("DELETE FROM pending_changes")
	require.NoError(t, f.addon.sync(t.Context(), f.pg(), []int64{a}))
	partial := f.pgRows()
	require.Len(t, partial, 1)
	require.Equal(t, 2, partial[a].Gen)
	f.restartPG(dsn)
	_, embedded := f.fake.Calls()
	f.settle()
	_, now := f.fake.Calls()
	assert.Equal(t, 2*len(sentinelTexts)+2, now-embedded, "restart checks sentinels and embeds only the missing chunk plus its canary")
	rows := f.pgRows()
	require.Len(t, rows, 2)
	assert.Equal(t, partial[a], rows[a], "completed backfill is not wiped on restart")
	assert.Equal(t, 2, rows[b].Gen)
	for _, id := range []int64{a, b} {
		var dimensions int
		require.NoError(t, f.pg().pool.QueryRow(t.Context(), `SELECT vector_dims(embedding) FROM chunk_vectors WHERE archive=$1 AND chunk_id=$2`, f.pg().archive, id).Scan(&dimensions))
		assert.Equal(t, 768, dimensions)
	}
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
	assert.Empty(t, denseReason(t, f.addon))
	var text string
	require.NoError(t, f.st.Reader().QueryRowContext(t.Context(), "SELECT text FROM chunks WHERE id=?", a).Scan(&text))
	assert.Equal(t, "deploy the release", text, "rebuild leaves SQLite content unchanged")
}

func TestPGLegacyFixedColumnUpgrade(t *testing.T) {
	dsn := pgtest.DSN(t)
	conn, err := pgx.Connect(t.Context(), dsn)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	for _, ddl := range schema {
		_, err := conn.Exec(t.Context(), strings.ReplaceAll(ddl, "halfvec NOT NULL", "halfvec(1024) NOT NULL"))
		require.NoError(t, err)
	}
	_, err = conn.Exec(t.Context(), `CREATE INDEX chunk_vectors_embedding ON chunk_vectors USING hnsw (embedding halfvec_cosine_ops)`)
	require.NoError(t, err)
	vec := make([]float32, 1024)
	vec[0] = 1
	_, err = conn.Exec(t.Context(), `INSERT INTO chunk_vectors VALUES ('legacy',1,'T1','C1','channel','joined','{}','1','2','h1',1,$1::halfvec)`, literal(vec))
	require.NoError(t, err)

	for _, dimensions := range []int{1024, 768, 1024} {
		idx, err := openPG(t.Context(), dsn, "legacy")
		require.NoError(t, err)
		require.NoError(t, idx.EnsureDimensions(t.Context(), dimensions))
		idx.Close()
	}
	var size, typmod int
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT vector_dims(embedding) FROM chunk_vectors WHERE archive='legacy'`).Scan(&size))
	assert.Equal(t, 1024, size, "schema upgrade preserves existing rows until the compatibility gate runs")
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT atttypmod FROM pg_attribute WHERE attrelid='chunk_vectors'::regclass AND attname='embedding'`).Scan(&typmod))
	assert.Equal(t, -1, typmod)
	var oldIndex *string
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT to_regclass('chunk_vectors_embedding')::text`).Scan(&oldIndex))
	assert.Nil(t, oldIndex)
}

func TestPGMixedDimensionsAndArchiveReset(t *testing.T) {
	dsn := pgtest.DSN(t)
	indexes := map[int]*pgIndex{}
	for _, dimensions := range []int{768, 1536} {
		idx, err := openPG(t.Context(), dsn, fmt.Sprintf("archive-%d", dimensions))
		require.NoError(t, err)
		t.Cleanup(idx.Close)
		require.NoError(t, idx.EnsureDimensions(t.Context(), dimensions))
		p := idx.(*pgIndex)
		indexes[dimensions] = p
		require.NoError(t, p.Advance(t.Context(), 1, nil, false))
		vec := make([]float32, dimensions)
		vec[0] = 1
		require.NoError(t, p.Apply(t.Context(), 1, []put{{ChunkID: 1, Hash: "h1", Meta: Meta{Team: "T1", Tier: "joined"}, Vector: vec}}, nil))
	}
	for dimensions, p := range indexes {
		vec := make([]float32, dimensions)
		vec[0] = 1
		hits, err := p.Dense(t.Context(), 1, Query{TeamID: "T1", Tiers: []string{"joined"}, Limit: 10}, vec)
		require.NoError(t, err)
		require.Len(t, hits, 1)
		assert.Zero(t, hits[0].Distance)
		require.NoError(t, pgx.BeginFunc(t.Context(), p.pool, func(tx pgx.Tx) error {
			for _, setting := range []string{"SET LOCAL enable_seqscan = off", "SET LOCAL plan_cache_mode = force_generic_plan"} {
				if _, err := tx.Exec(t.Context(), setting); err != nil {
					return err
				}
			}
			sql := fmt.Sprintf(`EXPLAIN SELECT chunk_id FROM chunk_vectors WHERE archive=$1 AND vector_dims(embedding)=%d ORDER BY embedding::halfvec(%d) <=> $2::halfvec LIMIT 10`, dimensions, dimensions)
			rows, err := tx.Query(t.Context(), sql, p.archive, literal(vec))
			if err != nil {
				return err
			}
			plan, err := pgx.CollectRows(rows, pgx.RowTo[string])
			assert.Contains(t, strings.Join(plan, "\n"), fmt.Sprintf("chunk_vectors_embedding_%d", dimensions))
			return err
		}))
	}
	p := indexes[768]
	_, err := p.pool.Exec(t.Context(), `CREATE TABLE unrelated (value text); INSERT INTO unrelated VALUES ('keep')`)
	require.NoError(t, err)
	require.NoError(t, p.Advance(t.Context(), 2, nil, true))
	own, err := p.Page(t.Context(), "", 0, 10)
	require.NoError(t, err)
	assert.Empty(t, own)
	other, err := indexes[1536].Page(t.Context(), "", 0, 10)
	require.NoError(t, err)
	assert.Equal(t, []int64{1}, other)
	var value string
	require.NoError(t, p.pool.QueryRow(t.Context(), `SELECT value FROM unrelated`).Scan(&value))
	assert.Equal(t, "keep", value)
}

func TestPGDiscoversFreshDimensions(t *testing.T) {
	for _, dimensions := range []int{64, 384, 4000} {
		t.Run(fmt.Sprint(dimensions), func(t *testing.T) {
			f := newPGFixture(t)
			f.fake.SetDim(dimensions)
			id := f.chunk("T1", "C1", "joined", "deploy", "h1")
			f.settle()
			res, err := f.addon.Dense(t.Context(), Query{TeamID: "T1", Text: "deploy", Tiers: []string{"joined"}, Limit: 10})
			require.NoError(t, err)
			require.Len(t, res.Hits, 1)
			assert.Equal(t, id, res.Hits[0].ChunkID)
		})
	}
}

func TestPGHalfvecReplyValidation(t *testing.T) {
	f := newPGFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy", "h1")
	f.settle()
	before := f.pgRows()[id]
	for _, value := range []float64{1e10, 1e-10} {
		f.fake.SetValue(value)
		f.addon.validated = false
		_, err := f.addon.step(t.Context())
		require.ErrorIs(t, err, embed.ErrInvalid)
		assert.Equal(t, before, f.pgRows()[id])
		assert.Zero(t, f.backlog())
	}
	f.fake.SetValue(0x1p-24)
	f.settle()
	assert.Equal(t, 2, f.pgRows()[id].Gen, "smallest nonzero halfvec value is supported")
	res, err := f.addon.Dense(t.Context(), Query{TeamID: "T1", Text: "deploy", Tiers: []string{"joined"}, Limit: 10})
	require.NoError(t, err)
	require.Len(t, res.Hits, 1)
	assert.Equal(t, id, res.Hits[0].ChunkID)
}

func TestPGInvalidDimensionsDoNotDiscardVectors(t *testing.T) {
	f := newPGFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy", "h1")
	f.settle()
	before := f.pgRows()[id]
	f.fake.SetDim(63)
	f.addon.validated = false
	_, err := f.addon.step(t.Context())
	require.ErrorIs(t, err, embed.ErrDimension)
	assert.Equal(t, before, f.pgRows()[id])
	assert.Zero(t, f.backlog())
}
