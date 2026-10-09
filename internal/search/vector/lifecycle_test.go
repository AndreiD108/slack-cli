package vector

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// A model swapped between two calls, with no outage any call saw, is caught
// by the sentinel each request carries: the batch is discarded and the
// generation advances before anything is written.
func TestSilentEmbedderSwapCaught(t *testing.T) {
	f := newFixture(t)
	old := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	epoch, _ := f.addon.embed.State()

	f.fake.SetSeed(7)
	id := f.chunk("T1", "C1", "joined", "lunch at noon", "h2")
	_, err := f.addon.step(t.Context())
	require.ErrorIs(t, err, errCanary)
	now, _ := f.addon.embed.State()
	assert.Equal(t, epoch, now, "no outage was seen")
	_, ok := f.mem.row(id)
	assert.False(t, ok, "nothing from the new model was written under the old generation")
	assert.EqualValues(t, 1, f.backlog())
	assert.Equal(t, wire.SemanticValidating, denseReason(t, f.addon))

	f.settle()
	assert.Equal(t, 2, f.mem.gen)
	for _, chunk := range []int64{old, id} {
		r, ok := f.mem.row(chunk)
		require.True(t, ok)
		assert.Equal(t, 2, r.Gen)
	}
}

func TestQueryAfterSilentSwapIsValidating(t *testing.T) {
	f := newFixture(t)
	f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	f.fake.SetSeed(7)
	assert.Equal(t, wire.SemanticValidating, denseReason(t, f.addon), "the query vector would come from another model")
	assert.Equal(t, wire.SemanticValidating, denseReason(t, f.addon), "pending until the worker checks the sentinels")
	f.settle()
	assert.Empty(t, denseReason(t, f.addon))
}

func TestDatabaseOutageAndRecovery(t *testing.T) {
	f := newFixture(t)
	f.settle()
	require.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)

	f.mem.fail = dbError{errors.New("connection refused")}
	assert.Equal(t, wire.SemanticDatabaseUnavailable, denseReason(t, f.addon))
	h := f.addon.Health(t.Context())
	assert.Equal(t, wire.VectorDegraded, h.State, "a failed query is reported until a call succeeds")
	assert.Equal(t, wire.SemanticDatabaseUnavailable, h.Reason)

	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	_, err := f.addon.step(t.Context())
	require.Error(t, err)
	assert.EqualValues(t, 1, f.backlog(), "the backlog waits for the database")

	f.mem.fail = nil
	assert.Equal(t, wire.VectorDegraded, f.addon.Health(t.Context()).State, "still failed until the worker checks")
	f.settle()
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
	_, ok := f.mem.row(id)
	assert.True(t, ok)
}

func TestIdleWorkerClearsFaultFromQuery(t *testing.T) {
	f := newFixture(t)
	f.settle()
	f.mem.fail = dbError{errors.New("connection refused")}
	require.Equal(t, wire.SemanticDatabaseUnavailable, denseReason(t, f.addon))
	f.mem.fail = nil
	f.settle()
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State, "an idle step pings the database")
}

// A crash between a reset(all)'s ack and the flag's clear leaves
// embedder_changed set with nothing queued; the restarted worker clears it.
func TestStrandedChangeFlagCleared(t *testing.T) {
	f := newFixture(t)
	f.settle()
	f.mem.changed = true
	f.addon = f.newAddon()
	f.settle()
	assert.False(t, f.mem.changed)
	assert.Equal(t, wire.VectorReady, f.addon.Health(t.Context()).State)
}

// A query that captured generation 1, then resumes after the worker caught
// a silent swap and validated generation 2, must not pair its new-model
// vector with the generation 1 rows still waiting for the reset.
func TestQueryCapturedBeforeSwapRefused(t *testing.T) {
	f := newFixture(t)
	f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	u, gen, epoch := f.addon.unavailable()
	require.Nil(t, u)
	require.Equal(t, 1, gen)

	f.fake.SetSeed(7)
	f.exec(`INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at) VALUES ('T1', 'C1', 'rebuild', 0)`)
	f.chunk("T1", "C1", "joined", "lunch at noon", "h2")
	_, err := f.addon.step(t.Context())
	require.ErrorIs(t, err, errCanary)
	f.settle()
	require.Equal(t, 2, f.mem.gen)
	require.Equal(t, 1, f.mem.rows[1].Gen, "generation 1 rows remain while the reset waits")

	_, err = f.addon.denseAt(t.Context(), Query{TeamID: "T1", Text: "deploy", Tiers: []string{"joined"}, Limit: 10}, gen, epoch)
	var got *Unavailable
	require.ErrorAs(t, err, &got)
	assert.Equal(t, wire.SemanticValidating, got.Reason)
	_, err = f.addon.embedChecked(t.Context(), []string{"deploy"}, modeChunk, gen)
	require.ErrorIs(t, err, errCanary, "a worker batch that captured generation 1 is refused too")
	assert.Empty(t, denseReason(t, f.addon), "a fresh query under generation 2 runs")
}
