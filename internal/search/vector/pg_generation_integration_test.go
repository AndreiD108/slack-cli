//go:build integration

package vector

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPGAdvanceRollsBackDeletion(t *testing.T) {
	f := newPGFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy", "h1")
	f.settle()
	before := f.pgRows()[id]
	sentinels, err := f.pg().Sentinels(t.Context(), 1)
	require.NoError(t, err)
	err = f.pg().Advance(t.Context(), 2, []sentinel{{ID: 0, Mode: "invalid", Vector: []float32{1}}}, true)
	require.Error(t, err)
	assert.Equal(t, before, f.pgRows()[id])
	gen, changed, err := f.pg().Generation(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 1, gen)
	assert.False(t, changed)
	after, err := f.pg().Sentinels(t.Context(), 1)
	require.NoError(t, err)
	assert.Equal(t, sentinels, after)
}

func TestPGAdvanceWaitsForOldWriteThenDeletesIt(t *testing.T) {
	f := newPGFixture(t)
	f.settle()
	p := f.pg()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	blocker, err := pgx.ConnectConfig(ctx, p.pool.Config().ConnConfig.Copy())
	require.NoError(t, err)
	defer func() { _ = blocker.Close(context.Background()) }()
	_, err = blocker.Exec(ctx, `SELECT pg_advisory_lock(47123)`)
	require.NoError(t, err)
	_, err = p.pool.Exec(ctx, `CREATE FUNCTION pause_vector_write() RETURNS trigger LANGUAGE plpgsql AS $$
 BEGIN PERFORM pg_advisory_xact_lock(47123); RETURN NEW; END $$;
 CREATE TRIGGER pause_vector_write BEFORE INSERT ON chunk_vectors FOR EACH ROW EXECUTE FUNCTION pause_vector_write()`)
	require.NoError(t, err)
	vec := make([]float32, 1024)
	vec[0] = 1
	u := put{ChunkID: 1, Hash: "h1", Meta: Meta{Team: "T1", Tier: "joined"}, Vector: vec}
	applied := make(chan error, 1)
	go func() { applied <- p.Apply(ctx, 1, []put{u}, nil) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := blocker.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_locks WHERE locktype='advisory' AND NOT granted AND objid=47123)`).Scan(&waiting)
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond, "Apply must reach its insert while holding the generation lock")
	advanced := make(chan error, 1)
	go func() { advanced <- p.Advance(ctx, 2, nil, true) }()
	require.Eventually(t, func() bool {
		var waiting bool
		err := blocker.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE datname=current_database()
 AND wait_event_type='Lock' AND query LIKE 'INSERT INTO generations%')`).Scan(&waiting)
		return err == nil && waiting
	}, 3*time.Second, 10*time.Millisecond, "Advance must wait for Apply's generation lock")
	_, err = blocker.Exec(ctx, `SELECT pg_advisory_unlock(47123)`)
	require.NoError(t, err)
	require.NoError(t, <-applied)
	require.NoError(t, <-advanced)
	assert.Empty(t, f.pgRows(), "the old write finishes before the generation is cleared")
	require.ErrorAs(t, p.Apply(ctx, 1, []put{u}, nil), &errGenerationMoved{})
	assert.Empty(t, f.pgRows(), "stale writes cannot restore deleted rows")
}
