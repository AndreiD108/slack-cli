//go:build integration

package search

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/embed/embedtest"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/search/vector/pgtest"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestMain(m *testing.M) { pgtest.Main(m) }

// startAddon runs the vector addon over f's store, a fake embedder, and a
// fresh Postgres database, and waits until it is ready.
func (f *fixture) startAddon() (*vector.Addon, *embedtest.Fake) {
	f.t.Helper()
	fake := embedtest.Start(f.t)
	a := vector.New(config.Vector{DSN: pgtest.DSN(f.t), EmbedSocket: fake.Socket}, f.st,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		a.Run(ctx)
		close(done)
	}()
	f.t.Cleanup(func() {
		cancel()
		<-done
	})
	f.waitReady(a)
	return a, fake
}

func (f *fixture) waitReady(a *vector.Addon) {
	f.t.Helper()
	require.Eventually(f.t, func() bool { return a.Health(f.t.Context()).State == wire.VectorReady },
		30*time.Second, 50*time.Millisecond, "the vector addon never became ready")
}

func (f *fixture) seedSemantic() {
	f.add(post("C1", at(0, 10), "U2", "deploy deploy release"), post("P1", at(0, 20), "U2", "deploy notes"),
		post("D1", at(0, 30), "U2", "lunch plans"), post("G1", at(0, 40), "U3", "weekend hike"))
	f.drain()
}

func TestFusionThroughVectorAddon(t *testing.T) {
	f := newFixture(t)
	f.seedSemantic()
	keyword := f.search(wire.SearchQuery{Query: "deploy", Limit: 10})
	assert.Equal(t, []string{"C1", "P1"}, convIDs(keyword))

	a, _ := f.startAddon()
	f.s.Dense = a
	r := f.search(wire.SearchQuery{Query: "deploy", Limit: 10})
	ids := convIDs(r)
	require.Len(t, ids, 4, "dense-only chunks join the fused list")
	assert.Equal(t, []string{"C1", "P1"}, ids[:2], "chunks both legs rank come first")
	assert.ElementsMatch(t, []string{"D1", "G1"}, ids[2:])
	assert.Empty(t, r.RetrievalCapped)
	assert.Empty(t, r.Footers)
	assert.Equal(t, wire.SearchOK, r.Status)

	r = f.search(wire.SearchQuery{Query: "deploy", Limit: 10, Mode: wire.SearchKeyword})
	assert.Equal(t, []string{"C1", "P1"}, convIDs(r), "--mode keyword: no dense-only chunk with the addon on")
	assert.Empty(t, r.Footers)

	r = f.search(wire.SearchQuery{Query: "deploy", Limit: 2})
	assert.Equal(t, []string{"C1", "P1"}, convIDs(r), "--limit 2: the two best units, both legs agreeing")
	assert.Equal(t, 2, r.Dropped, "the dense-only units past --limit")
	assert.Empty(t, r.RetrievalCapped, "--limit does not set the candidate count")
}

// chunkIDs lists the chunk ids the dense leg returns for text over every tier.
func (f *fixture) denseChunks(a *vector.Addon, text string) []int64 {
	f.t.Helper()
	res, err := a.Dense(f.t.Context(), vector.Query{
		TeamID: team, Text: text, Tiers: []string{"joined", "unjoined", "monitoring"}, Limit: 100,
	})
	require.NoError(f.t, err)
	var got []int64
	for _, h := range res.Hits {
		got = append(got, h.ChunkID)
	}
	return got
}

func TestMonitoringTierHoldsNoVectors(t *testing.T) {
	f := newFixture(t)
	f.addAlerts("")
	f.add(post("C1", at(0, 10), "U2", "deploy deploy release"), post("C3", at(0, 20), "U2", "disk full on db-1"))
	f.drain()
	a, _ := f.startAddon()
	f.s.Dense = a
	require.Len(t, f.denseChunks(a, "disk"), 2, "both joined chunks embedded")

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMonitoring("C3", store.MonitoringOn)
		return err
	})
	f.drain()
	var alert int64
	require.NoError(t, f.st.Reader().QueryRow("SELECT id FROM chunks WHERE conversation_id = 'C3'").Scan(&alert))
	require.Eventually(t, func() bool { return !slices.Contains(f.denseChunks(a, "disk"), alert) },
		30*time.Second, 50*time.Millisecond, "the vector of a chunk moved to the monitoring tier is dropped")
	r := f.search(wire.SearchQuery{Query: "disk", Monitoring: true})
	assert.Equal(t, []string{"C3"}, convIDs(r), "keyword only, still found")

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMonitoring("C3", store.MonitoringOff)
		return err
	})
	f.drain()
	require.Eventually(t, func() bool { return slices.Contains(f.denseChunks(a, "disk"), alert) },
		30*time.Second, 50*time.Millisecond, "off re-embeds the chunk")
}

func TestChunkerVersionRebuildReusesVectors(t *testing.T) {
	f := newFixture(t)
	f.seedSemantic()
	a, fake := f.startAddon()
	_, embedded := fake.Calls()

	f.exec(`INSERT INTO chunker_versions (team_id, version) VALUES (?, 1000)
		ON CONFLICT DO UPDATE SET version = excluded.version`, team)
	ix := index.New(f.st, slog.New(slog.NewTextHandler(io.Discard, nil)))
	require.NoError(t, ix.CheckVersions(t.Context()))
	require.NoError(t, ix.Drain(t.Context()))
	f.waitReady(a)
	_, after := fake.Calls()
	assert.Equal(t, embedded, after, "rebuilt chunks with unchanged text copy their vectors")

	var want []int64
	rows, err := f.st.Reader().QueryContext(t.Context(), "SELECT id FROM chunks WHERE team_id = ?", team)
	require.NoError(t, err)
	for rows.Next() {
		var id int64
		require.NoError(t, rows.Scan(&id))
		want = append(want, id)
	}
	require.NoError(t, rows.Err())
	require.NoError(t, rows.Close())
	require.Len(t, want, 4)

	res, err := a.Dense(t.Context(), vector.Query{TeamID: team, Text: "deploy", Tiers: []string{"joined", "unjoined"}, Limit: 100})
	require.NoError(t, err)
	var got []int64
	for _, h := range res.Hits {
		got = append(got, h.ChunkID)
	}
	assert.ElementsMatch(t, want, got, "vector rows follow the rebuilt chunk ids; the old ones are gone")
}

func TestSemanticModeThroughVectorAddon(t *testing.T) {
	f := newFixture(t)
	f.seedSemantic()
	a, fake := f.startAddon()
	f.s.Dense = a

	res, err := a.Dense(t.Context(), vector.Query{TeamID: team, Text: "deploy", Tiers: []string{"joined"}, Limit: 100})
	require.NoError(t, err)
	var scores []float64
	var related []vector.Hit
	for _, h := range res.Hits {
		if 1-h.Distance > 0 {
			related = append(related, h)
			scores = append(scores, (1-h.Distance)/(1-res.Hits[0].Distance))
		}
	}
	var want []string
	for _, i := range Trim(scores, DenseKnee) {
		var conv string
		require.NoError(t, f.st.Reader().QueryRow("SELECT conversation_id FROM chunks WHERE id = ?", related[i].ChunkID).Scan(&conv))
		want = append(want, conv)
	}
	r := f.search(wire.SearchQuery{Query: "deploy", Mode: wire.SearchSemantic})
	assert.Equal(t, want, convIDs(r), "nearest first, trimmed by the dense knee")
	assert.Equal(t, []string{"C1", "P1"}, convIDs(r)[:2])
	assert.Equal(t, len(related)-len(want), r.Dropped, "unrelated vectors are no match, not drops")

	r = f.search(wire.SearchQuery{Query: "zzqx", Mode: wire.SearchSemantic})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "orthogonal vectors have no positive similarity")

	r = f.search(wire.SearchQuery{Query: "deploy release", Mode: wire.SearchSemantic, All: true})
	assert.Equal(t, []string{"C1"}, convIDs(r), "--all filters the dense leg")

	fake.SetDown(true)
	_, err = f.s.Search(t.Context(), f.sc, wire.SearchQuery{Query: "deploy", Mode: wire.SearchSemantic})
	e := failure.From(err)
	require.Equal(t, failure.Remote, e.Class, err)
	assert.Equal(t, wire.SemanticEmbedderUnavailable, e.Details["reason"])
	assert.NotEmpty(t, e.Details["message"])
}
