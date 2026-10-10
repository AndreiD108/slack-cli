package vector

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/embed"
)

func reason(t *testing.T, a *Addon) string {
	t.Helper()
	u, _, _ := a.unavailable()
	if u == nil {
		return ""
	}
	return u.Reason
}

func denseReason(t *testing.T, a *Addon) string {
	t.Helper()
	_, err := a.Dense(t.Context(), Query{TeamID: "T1", Text: "deploy", Tiers: []string{"joined"}, Limit: 10})
	var u *Unavailable
	if !errors.As(err, &u) {
		require.NoError(t, err)
		return ""
	}
	return u.Reason
}

func TestGateFirstConnect(t *testing.T) {
	f := newFixture(t)
	assert.Equal(t, wire.SemanticValidating, denseReason(t, f.addon), "before the first connect")
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	assert.Equal(t, 1, f.mem.gen)
	assert.False(t, f.mem.changed)
	assert.Len(t, f.mem.sentinels, 2*len(sentinelTexts), "each sentinel in query and chunk mode")
	assert.Zero(t, f.backlog(), "the reset queued on first connect drained")
	r, ok := f.mem.row(id)
	require.True(t, ok)
	assert.Equal(t, "h1", r.Hash)
	assert.Equal(t, 1, r.Gen)
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
	assert.Empty(t, denseReason(t, f.addon))
}

func TestGateNoisePasses(t *testing.T) {
	f := newFixture(t)
	f.settle()
	f.fake.SetNoise(0.0005)
	f.addon = f.newAddon()
	f.settle()
	assert.Equal(t, 1, f.mem.gen, "near-identical vectors are the same embedder")
	assert.False(t, f.mem.changed)
}

func TestGateEmbedderSwap(t *testing.T) {
	f := newFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	before, _ := f.mem.row(id)

	// The embedder restarts with another model: the idle probe sees the
	// outage and the recovery, and the gate goes pending.
	f.fake.Stop()
	require.Error(t, f.addon.embed.Ready(t.Context()))
	assert.Equal(t, wire.SemanticEmbedderUnavailable, reason(t, f.addon))
	f.fake.SetSeed(7)
	f.fake.Restart(t)
	require.NoError(t, f.addon.embed.Ready(t.Context()))
	assert.Equal(t, wire.SemanticValidating, denseReason(t, f.addon), "pending until the sentinels are checked")

	// Hold the reset behind a rebuild so the changed state is visible.
	f.exec(`INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at) VALUES ('T1', 'C1', 'rebuild', 0)`)
	f.settle()
	assert.Equal(t, 2, f.mem.gen)
	assert.True(t, f.mem.changed)
	assert.Empty(t, f.mem.rows, "old vectors are deleted before backfill")
	h := f.addon.Health(t.Context())
	assert.Equal(t, wire.SemanticEmbedderChanged, h.Reason)
	assert.Equal(t, 2, h.Generation)
	res, err := f.addon.Dense(t.Context(), Query{TeamID: "T1", Text: "deploy", Tiers: []string{"joined"}, Limit: 10})
	require.NoError(t, err)
	assert.True(t, res.Changed)
	assert.Empty(t, res.Hits, "old-generation rows are never compared with new query vectors")

	f.exec("DELETE FROM pending_changes")
	f.settle()
	assert.False(t, f.mem.changed)
	after, _ := f.mem.row(id)
	assert.Equal(t, 2, after.Gen)
	assert.NotEqual(t, before.vec, after.vec, "re-embedded by the new embedder")
	fresh, _, ok, err := f.addon.embedSentinels(t.Context())
	require.NoError(t, err)
	require.True(t, ok)
	assert.True(t, matches(f.mem.sentinels, fresh), "stored sentinels refreshed")
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
}

func TestGateEmbedFailureStaysPending(t *testing.T) {
	f := newFixture(t)
	f.fake.SetDown(true)
	_, err := f.addon.step(t.Context())
	require.ErrorIs(t, err, embed.ErrUnavailable)
	assert.Equal(t, 0, f.mem.gen, "no generation from a failed check")
	assert.Equal(t, wire.SemanticEmbedderUnavailable, denseReason(t, f.addon))
	assert.Equal(t, wire.SemanticEmbedderUnavailable, f.addon.Health(t.Context()).Reason)

	f.fake.SetDown(false)
	f.settle()
	assert.Equal(t, 1, f.mem.gen)
	assert.Empty(t, reason(t, f.addon))
}

func TestGateInvalidDimensionsRecover(t *testing.T) {
	f := newFixture(t)
	f.fake.SetDim(63)
	_, err := f.addon.step(t.Context())
	require.ErrorIs(t, err, embed.ErrDimension)
	assert.Zero(t, f.mem.gen)
	f.fake.SetDim(384)
	f.settle()
	assert.Equal(t, 1, f.mem.gen)
	assert.Empty(t, denseReason(t, f.addon))
}

func TestGateQueryDimension(t *testing.T) {
	f := newFixture(t)
	f.settle()
	f.fake.SetDim(63)
	assert.Equal(t, wire.SemanticEmbedderDimension, denseReason(t, f.addon))
	f.fake.SetDim(1024)
	assert.Empty(t, denseReason(t, f.addon), "bad replies do not permanently stop the addon")
}

func TestEmbedFailureKeepsExistingVectors(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		f := newFixture(t)
		id := f.chunk("T1", "C1", "joined", "deploy", "h1")
		f.settle()
		before, _ := f.mem.row(id)
		f.addon = f.newAddon()
		if mismatch {
			f.fake.SetDim(63)
		} else {
			f.fake.SetDown(true)
		}
		_, err := f.addon.step(t.Context())
		require.Error(t, err)
		after, ok := f.mem.row(id)
		require.True(t, ok)
		assert.Equal(t, before, after)
		assert.Equal(t, 1, f.mem.gen)
		assert.Zero(t, f.backlog())
	}
}

func TestMalformedSentinelsKeepExistingVectors(t *testing.T) {
	for _, value := range []float64{0, 1e100, 1e-100, 1e10, 1e-10, 0x1p-25} {
		f := newFixture(t)
		id := f.chunk("T1", "C1", "joined", "deploy", "h1")
		f.settle()
		before, _ := f.mem.row(id)
		f.addon = f.newAddon()
		f.fake.SetValue(value)
		_, err := f.addon.step(t.Context())
		require.ErrorIs(t, err, embed.ErrInvalid)
		after, ok := f.mem.row(id)
		require.True(t, ok)
		assert.Equal(t, before, after)
		assert.Equal(t, 1, f.mem.gen)
		assert.Zero(t, f.backlog())
	}
}

func TestInconsistentDiscoveryKeepsExistingVectors(t *testing.T) {
	for _, acrossModes := range []bool{false, true} {
		f := newFixture(t)
		id := f.chunk("T1", "C1", "joined", "deploy", "h1")
		f.settle()
		before, _ := f.mem.row(id)
		f.addon = f.newAddon()
		if acrossModes {
			f.fake.SetQueryDim(768)
		} else {
			f.fake.SetMixed(true)
		}
		_, err := f.addon.step(t.Context())
		require.ErrorIs(t, err, embed.ErrDimension)
		after, ok := f.mem.row(id)
		require.True(t, ok)
		assert.Equal(t, before, after)
		assert.Equal(t, 1, f.mem.gen)
		assert.Zero(t, f.backlog())
		f.fake.SetQueryDim(0)
		f.fake.SetMixed(false)
		f.settle()
		assert.Equal(t, 1, f.mem.gen, "recovery preserves the generation without a restart")
	}
}

func TestWorkerDiscoversLiveDimensionChange(t *testing.T) {
	f := newFixture(t)
	old := f.chunk("T1", "C1", "joined", "deploy", "h1")
	f.settle()
	f.fake.SetDim(384)
	added := f.chunk("T1", "C1", "joined", "lunch", "h2")
	_, err := f.addon.step(t.Context())
	require.ErrorIs(t, err, errCanary)
	require.Equal(t, 1, f.mem.gen)
	assert.NotContains(t, f.mem.rows, added)
	f.settle()
	assert.Equal(t, 2, f.mem.gen)
	for _, id := range []int64{old, added} {
		row, ok := f.mem.row(id)
		require.True(t, ok)
		assert.Len(t, row.vec, 384)
		assert.Equal(t, 2, row.Gen)
	}
}

func TestBatchFromOldGenerationDiscarded(t *testing.T) {
	f := newFixture(t)
	f.settle()
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.mem.gen = 5 // another advance won the race
	f.mem.sentinels = nil
	_, err := f.addon.step(t.Context())
	require.ErrorAs(t, err, &errGenerationMoved{})
	_, ok := f.mem.row(id)
	assert.False(t, ok, "the batch was not written")
	assert.EqualValues(t, 1, f.backlog(), "its backlog row stays")
	f.settle()
	r, ok := f.mem.row(id)
	require.True(t, ok)
	assert.Equal(t, 6, r.Gen, "re-validated, then embedded under the new generation")
}

func TestSentinelThresholdOnFake(t *testing.T) {
	a := []float32{1, 0, 0}
	assert.InDelta(t, 1, cosine(a, []float32{2, 0, 0}), 1e-9)
	assert.InDelta(t, 0, cosine(a, []float32{0, 1, 0}), 1e-9)
	assert.Zero(t, cosine(a, []float32{1, 0}))
	assert.False(t, matches([]sentinel{{ID: 0, Mode: modeQuery, Vector: a}}, nil))
}
