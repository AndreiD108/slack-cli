package search

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type countedQuery struct {
	db    *sql.Tx
	calls int
	first string
	args  []any
}

func (q *countedQuery) QueryContext(ctx context.Context, sql string, args ...any) (*sql.Rows, error) {
	q.calls++
	if q.calls == 1 {
		q.first = sql
		q.args = append([]any(nil), args...)
	}
	return q.db.QueryContext(ctx, sql, args...)
}

func TestCandidateCachePreservesHashTierAndMissingChecks(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("lantern")), post("C1", at(1, 10), "U1", long("stale")))
	f.drain()
	h := f.chunkOf("C1", at(0, 10))
	stale := f.chunkOf("C1", at(1, 10))
	f.add(post("C1", at(1, 10), "U1", long("edited")))
	p, err := f.s.plan(t.Context(), f.sc, wire.SearchQuery{Query: "lantern", IncludeUnjoined: true})
	require.NoError(t, err)
	tx, err := f.st.Reader().BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	q := &countedQuery{db: tx}
	chunks, convs := map[int64]chunk{}, map[string]store.Conversation{}
	hits := []Hit{{ChunkID: h.ChunkID}, {ChunkID: 999999}, {ChunkID: stale.ChunkID}}
	got, err := f.s.validate(t.Context(), q, team, p, []store.Tier{store.TierJoined}, hits, chunks, convs)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, 2, q.calls)
	for _, tc := range []struct {
		hash string
		tier store.Tier
		want int
	}{
		{"wrong", store.TierJoined, 0}, {h.Hash, store.TierUnjoined, 0}, {h.Hash, store.TierJoined, 1},
	} {
		hits[0].Hash = tc.hash
		got, err = f.s.validate(t.Context(), q, team, p, []store.Tier{tc.tier}, hits, chunks, convs)
		require.NoError(t, err)
		assert.Len(t, got, tc.want)
		assert.Equal(t, 2, q.calls, "metadata including absent IDs reused; acceptance still checked")
	}
	rows, err := tx.QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+q.first, q.args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	identityLookup := false
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		identityLookup = identityLookup || strings.Contains(detail, "USING INTEGER PRIMARY KEY")
	}
	require.NoError(t, rows.Err())
	assert.True(t, identityLookup, "candidate IDs must not scan the team's time index")
	other := map[int64]chunk{}
	require.NoError(t, loadChunks(t.Context(), tx, "OTHER", []any{h.ChunkID}, other))
	assert.Empty(t, other, "primary-key lookup must retain the team fence")
}
