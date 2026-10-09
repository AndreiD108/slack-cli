package vector

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *fixture) texts() int {
	_, n := f.fake.Calls()
	return n
}

func (f *fixture) reset(team any) {
	f.t.Helper()
	f.exec(`INSERT INTO embed_backlog (team_id, op, enqueued_at) VALUES (?, 'reset', 0)`, team)
}

func TestDrainAddEditRemove(t *testing.T) {
	f := newFixture(t)
	a := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	b := f.chunk("T1", "C1", "joined", "lunch at noon", "h2")
	f.settle()
	ra, ok := f.mem.row(a)
	require.True(t, ok)
	_, ok = f.mem.row(b)
	require.True(t, ok)

	f.edit(a, "deploy postponed", "h3")
	f.settle()
	edited, ok := f.mem.row(a)
	require.True(t, ok)
	assert.Equal(t, "h3", edited.Hash)
	assert.NotEqual(t, ra.vec, edited.vec, "re-embedded from the new text")

	f.remove(b)
	f.settle()
	_, ok = f.mem.row(b)
	assert.False(t, ok)
	assert.Equal(t, 1, f.mem.size())
	assert.Zero(t, f.backlog())
}

func TestDrainCopiesByHash(t *testing.T) {
	f := newFixture(t)
	f.settle()
	base := f.texts()
	a := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	b := f.chunk("T1", "C2", "joined", "deploy the release", "h1")
	f.settle()
	assert.Equal(t, base+2, f.texts(), "one embedding, plus the sentinel check, for two chunks with one hash")
	c := f.chunk("T1", "C3", "joined", "deploy the release", "h1")
	f.settle()
	assert.Equal(t, base+2, f.texts(), "a later chunk copies the stored vector")
	ra, _ := f.mem.row(a)
	for _, id := range []int64{b, c} {
		r, ok := f.mem.row(id)
		require.True(t, ok)
		assert.Equal(t, ra.vec, r.vec)
		assert.Equal(t, "h1", r.Hash)
	}
}

func TestTierChangeRefreshesMetadataOnly(t *testing.T) {
	f := newFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	f.settle()
	base := f.texts()
	f.exec("UPDATE chunks SET tier = 'unjoined' WHERE id = ?", id)
	f.exec(`INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at) VALUES ('T1', ?, 'h1', 'add', 0)`, id)
	f.settle()
	r, ok := f.mem.row(id)
	require.True(t, ok)
	assert.Equal(t, "unjoined", r.Meta.Tier)
	assert.Equal(t, base, f.texts(), "no embedding for a metadata change")
}

func TestResetWaitsForRebuildInScope(t *testing.T) {
	f := newFixture(t)
	f.settle()
	f.exec(`INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at) VALUES ('T2', 'C9', 'rebuild', 0)`)
	f.reset("T1")
	f.settle()
	assert.Zero(t, f.backlog(), "a rebuild in another team does not hold the reset")

	f.exec(`INSERT INTO pending_changes (team_id, conversation_id, op, enqueued_at) VALUES ('T1', 'C1', 'rebuild', 0)`)
	f.reset("T1")
	f.exec(`INSERT INTO chunks (team_id, conversation_id, container, container_key, ordinal, conversation_kind,
			tier, ts_min, ts_max, author_ids, text, token_count, hash)
		VALUES ('T1', 'C1', 'timeline', 'k', 0, 'channel', 'joined', '1.000000', '2.000000', '[]', 'rebuilt text', 1, 'h9')`)
	idle, err := f.addon.step(t.Context())
	require.NoError(t, err)
	assert.True(t, idle, "the reset waits while its team rebuilds")
	assert.EqualValues(t, 1, f.backlog())
	assert.Zero(t, f.mem.size())

	f.exec("DELETE FROM pending_changes WHERE team_id = 'T1'")
	f.settle()
	assert.Zero(t, f.backlog())
	assert.Equal(t, 1, f.mem.size(), "the reset embeds a chunk that queued no add row")
}

func TestResetDeletesOrphansInItsTeamOnly(t *testing.T) {
	f := newFixture(t)
	a := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	b := f.chunk("T2", "C2", "joined", "deploy the release", "h1")
	f.settle()
	require.Equal(t, 2, f.mem.size())

	// A purge deletes the chunks with no remove rows and queues reset(team).
	f.exec("DELETE FROM chunks")
	f.reset("T1")
	f.settle()
	_, ok := f.mem.row(a)
	assert.False(t, ok, "T1's row without a chunk is deleted")
	_, ok = f.mem.row(b)
	assert.True(t, ok, "T2's rows are outside the reset")

	f.reset(nil)
	f.settle()
	assert.Zero(t, f.mem.size(), "reset of every team")
}

func TestWorkerPausesWhileEmbedderDown(t *testing.T) {
	f := newFixture(t)
	f.settle()
	f.fake.SetDown(true)
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	for range 3 {
		_, err := f.addon.step(t.Context())
		require.Error(t, err)
	}
	assert.EqualValues(t, 1, f.backlog(), "the backlog row waits")
	_, ok := f.mem.row(id)
	assert.False(t, ok)

	f.fake.SetDown(false)
	f.settle()
	_, ok = f.mem.row(id)
	assert.True(t, ok)
	assert.Zero(t, f.backlog())
}

func TestRunDrainsUntilCanceled(t *testing.T) {
	f := newFixture(t)
	id := f.chunk("T1", "C1", "joined", "deploy the release", "h1")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		f.addon.Run(ctx)
		close(done)
	}()
	assert.Eventually(t, func() bool {
		_, ok := f.mem.row(id)
		return ok
	}, 5*time.Second, 20*time.Millisecond)

	later := f.chunk("T1", "C1", "joined", "lunch at noon", "h2")
	assert.Eventually(t, func() bool {
		_, ok := f.mem.row(later)
		return ok
	}, 5*time.Second, 20*time.Millisecond, "an idle worker picks up new rows")
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop on cancel")
	}
}

func TestMonitoringChunksLoseTheirVectorsAndAreNeverEmbedded(t *testing.T) {
	f := newFixture(t)
	a := f.chunk("T1", "C1", "joined", "[FIRING] HighErrorRate", "h1")
	f.settle()
	_, ok := f.mem.row(a)
	require.True(t, ok)
	base := f.texts()
	// The index moves the chunk into the monitoring tier and queues a remove.
	f.exec("UPDATE chunks SET tier = 'monitoring' WHERE id = ?", a)
	f.exec(`INSERT INTO embed_backlog (team_id, chunk_id, op, enqueued_at) VALUES ('T1', ?, 'remove', 0)`, a)
	f.settle()
	_, ok = f.mem.row(a)
	assert.False(t, ok, "the vector of a monitoring chunk is deleted")
	// A stray add for a monitoring chunk, and a reset, embed nothing.
	b := f.chunk("T1", "C1", "monitoring", "[RESOLVED] HighErrorRate", "h2")
	f.reset("T1")
	f.settle()
	_, ok = f.mem.row(b)
	assert.False(t, ok)
	assert.Equal(t, base, f.texts(), "no embedding for monitoring chunks")
	assert.Zero(t, f.backlog())
	// Back out of the tier, the chunk is embedded again.
	f.exec("UPDATE chunks SET tier = 'joined' WHERE id = ?", b)
	f.exec(`INSERT INTO embed_backlog (team_id, chunk_id, hash, op, enqueued_at) VALUES ('T1', ?, 'h2', 'add', 0)`, b)
	f.settle()
	_, ok = f.mem.row(b)
	assert.True(t, ok)
}
