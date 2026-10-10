package embed_test

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/search/embed"
	"github.com/AndreiD108/slack-cli/internal/search/embed/embedtest"
)

func float32s(v []float64) []float32 {
	out := make([]float32, len(v))
	for i, x := range v {
		out[i] = float32(x)
	}
	return out
}

func TestEpochMovesOnReadinessChange(t *testing.T) {
	fake := embedtest.Start(t)
	c := embed.New(fake.Socket)
	epoch, ready := c.State()
	assert.Zero(t, epoch)
	assert.False(t, ready)

	require.NoError(t, c.Ready(t.Context()))
	first, ready := c.State()
	assert.True(t, ready)
	require.NoError(t, c.Ready(t.Context()))
	same, _ := c.State()
	assert.Equal(t, first, same, "no change, no new epoch")

	fake.SetDown(true)
	require.ErrorIs(t, c.Ready(t.Context()), embed.ErrUnavailable)
	down, ready := c.State()
	assert.False(t, ready)
	assert.Greater(t, down, first)

	fake.SetDown(false)
	_, err := c.Query(t.Context(), "deploy")
	require.NoError(t, err)
	up, ready := c.State()
	assert.True(t, ready)
	assert.Greater(t, up, down)
}

func TestQueryCarriesInstructionAndChunksDoNot(t *testing.T) {
	fake := embedtest.Start(t)
	c := embed.New(fake.Socket)
	q, err := c.Query(t.Context(), "deploy the release")
	require.NoError(t, err)
	assert.Equal(t, float32s(embedtest.Vector("deploy the release", embed.QueryInstruction, 0, 0, 1024)), q)

	vs, err := c.Chunks(t.Context(), []string{"deploy the release", "lunch"})
	require.NoError(t, err)
	require.Len(t, vs, 2)
	assert.Equal(t, float32s(embedtest.Vector("deploy the release", "", 0, 0, 1024)), vs[0])
	assert.NotEqual(t, q, vs[0])

	none, err := c.Chunks(t.Context(), nil)
	require.NoError(t, err)
	assert.Nil(t, none)
}

func TestServerErrorIsUnavailableWithoutRetry(t *testing.T) {
	fake := embedtest.Start(t)
	c := embed.New(fake.Socket)
	fake.FailNext(1)
	_, err := c.Chunks(t.Context(), []string{"a"})
	require.ErrorIs(t, err, embed.ErrUnavailable)
	_, ready := c.State()
	assert.False(t, ready)
	_, err = c.Chunks(t.Context(), []string{"a"})
	require.NoError(t, err, "the next call is answered")
}

func TestDiscoveredDimensions(t *testing.T) {
	for _, dimensions := range []int{64, 128, 384, 768, 1536, 4000} {
		fake := embedtest.Start(t)
		fake.SetDim(dimensions)
		c := embed.New(fake.Socket)
		q, err := c.Query(t.Context(), "deploy")
		require.NoError(t, err)
		assert.Len(t, q, dimensions)
		chunks, err := c.Chunks(t.Context(), []string{"deploy"})
		require.NoError(t, err)
		require.Len(t, chunks, 1)
		assert.Len(t, chunks[0], dimensions)
	}
}

func TestWrongDimensionRetriedOnce(t *testing.T) {
	fake := embedtest.Start(t)
	c := embed.New(fake.Socket)
	fake.SetDim(63)
	_, err := c.Chunks(t.Context(), []string{"a"})
	require.ErrorIs(t, err, embed.ErrDimension)
	require.ErrorIs(t, err, embed.ErrInvalid)
	requests, _ := fake.Calls()
	assert.Equal(t, 2, requests)
	_, ready := c.State()
	assert.True(t, ready, "an answer with the wrong size is still an answer")
}

func TestUnsupportedDimensions(t *testing.T) {
	for _, dimensions := range []int{0, 1, 63, 4001} {
		fake := embedtest.Start(t)
		fake.SetDim(dimensions)
		_, err := embed.New(fake.Socket).Query(t.Context(), "deploy")
		require.ErrorIs(t, err, embed.ErrDimension)
	}
}

func TestMixedReplyDimensions(t *testing.T) {
	fake := embedtest.Start(t)
	fake.SetMixed(true)
	_, err := embed.New(fake.Socket).Chunks(t.Context(), []string{"deploy", "lunch"})
	require.ErrorIs(t, err, embed.ErrDimension)
}

func TestDegenerateVectorsAreInvalid(t *testing.T) {
	for _, value := range []float64{0, 1e100, 1e-100, 1e10, 1e-10, 0x1p-25} {
		fake := embedtest.Start(t)
		fake.SetValue(value)
		c := embed.New(fake.Socket)
		_, err := c.Query(t.Context(), "deploy")
		require.ErrorIs(t, err, embed.ErrInvalid)
		calls, _ := fake.Calls()
		assert.Equal(t, 2, calls)
	}
}

func TestStoppedSocketIsUnavailable(t *testing.T) {
	fake := embedtest.Start(t)
	c := embed.New(fake.Socket)
	fake.Stop()
	_, err := c.Query(t.Context(), "deploy")
	require.ErrorIs(t, err, embed.ErrUnavailable)
}

func TestStalledReadyGivesUp(t *testing.T) {
	fake := embedtest.Start(t)
	c := embed.New(fake.Socket)
	fake.SetStall(true)
	start := time.Now()
	require.ErrorIs(t, c.Ready(t.Context()), embed.ErrUnavailable)
	assert.Less(t, time.Since(start), 5*time.Second)
}
