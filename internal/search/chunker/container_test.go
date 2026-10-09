package chunker

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/search/chunker/tokens"
)

// sized is a message of exactly n tokens.
func sized(t *testing.T, ts string, n int) Message {
	t.Helper()
	head := "@u" + ts + ":"
	for k := n; k >= 0; k-- {
		text := head + strings.Repeat(" x", k)
		if c := tokens.Count(text); c == n {
			return Message{TS: ts, Author: "U" + ts, Text: text, Tokens: n}
		} else if c < n {
			break
		}
	}
	t.Fatalf("cannot build a %d-token message", n)
	return Message{}
}

func run(t *testing.T, sizes ...int) []Message {
	t.Helper()
	out := make([]Message, len(sizes))
	for i, n := range sizes {
		out[i] = sized(t, fmt.Sprintf("%03d", i), n)
	}
	return out
}

func repeat(n, size int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = size
	}
	return out
}

func members(c Chunk) []int { return c.Members }

func TestThreadAtOrBelowWholeUnitIsOneChunk(t *testing.T) {
	msgs := run(t, 200, 150, 50)
	chunks := Thread(msgs)
	require.Len(t, chunks, 1)
	assert.Equal(t, []int{0, 1, 2}, members(chunks[0]))
	assert.Equal(t, msgs[0].Text+"\n"+msgs[1].Text+"\n"+msgs[2].Text, chunks[0].Text)
	assert.Equal(t, "000", chunks[0].TSMin)
	assert.Equal(t, "002", chunks[0].TSMax)
	assert.Equal(t, []string{"U000", "U001", "U002"}, chunks[0].Authors)
}

func TestThreadInTheBandStaysWhole(t *testing.T) {
	chunks := Thread(run(t, 200, 200, 40)) // 440 tokens
	require.Len(t, chunks, 1)
	assert.Equal(t, []int{0, 1, 2}, members(chunks[0]))
}

func TestThreadSplitsOnMessageBoundariesWithOverlap(t *testing.T) {
	chunks := Thread(run(t, repeat(30, 20)...)) // 600 tokens: 2 pieces, cut at 300
	require.Len(t, chunks, 2)
	// piece 0 is 0..14 plus two trailing messages (20 < 30, then 40 ≤ 90).
	assert.Equal(t, seq(0, 17), members(chunks[0]))
	assert.Equal(t, seq(13, 30), members(chunks[1]))
	assert.Equal(t, 0, chunks[0].Ordinal)
	assert.Equal(t, 1, chunks[1].Ordinal)
}

func TestThreadKeepsBoundaryPartitionUnderMin(t *testing.T) {
	// 900 tokens → 3 pieces; the only boundaries leave a 20-token middle.
	chunks := Thread(run(t, 440, 20, 440))
	require.Len(t, chunks, 3)
	assert.Equal(t, []int{0, 1}, members(chunks[0]), "the 20-token middle is overlap")
	assert.Equal(t, []int{1}, members(chunks[1]), "neighbours above the 90 cap give no overlap")
	assert.Equal(t, []int{1, 2}, members(chunks[2]))
}

func TestThreadSplitsOnlyAnOversizedMessage(t *testing.T) {
	msgs := run(t, 20, 20, 20)
	para := strings.Repeat(" x", 199)
	msgs[1].Text = "@u001:" + para + "\n\n" + para + "\n\n" + para
	msgs[1].Tokens = tokens.Count(msgs[1].Text)
	require.Greater(t, msgs[1].Tokens, SplitAbove)
	chunks := Thread(msgs)
	// [0], then the big message in two pieces (round(600/300)), then [2].
	require.Len(t, chunks, 4)
	assert.Equal(t, []int{0}, members(chunks[0]), "the 20-token message alone is a piece; next neighbour is above the cap")
	assert.Equal(t, []int{0, 1}, members(chunks[1]), "first fragment gets the previous message")
	assert.Equal(t, []int{1, 2}, members(chunks[2]), "last fragment gets the next message")
	assert.Equal(t, []int{2}, members(chunks[3]))
	assert.True(t, strings.HasPrefix(chunks[1].Text, msgs[0].Text+"\n@u001:"))
	assert.Equal(t, msgs[1].Text, strings.TrimPrefix(chunks[1].Text, msgs[0].Text+"\n")+strings.TrimSuffix(chunks[2].Text, "\n"+msgs[2].Text))
}

func TestOverlapTakesNeighbourUpToCapWhole(t *testing.T) {
	msgs := run(t, 85, 100, 95, 10, 10, 10, 10)
	assert.Equal(t, 1, overlap(msgs, 0, -1, -1), "an 85-token neighbour is taken whole")
	assert.Equal(t, 0, overlap(msgs, 1, 1, len(msgs)), "a 100-token neighbour is skipped")
	assert.Equal(t, 0, overlap(msgs, 2, 1, len(msgs)), "a 95-token neighbour is skipped")
	assert.Equal(t, 3, overlap(msgs, 3, 1, len(msgs)), "takes until the 30 budget is reached")
}

func TestSeedGrowsBeforeThenAfterAndRefusesPastCap(t *testing.T) {
	msgs := run(t, 40, 30, 20, 30, 120)
	// seed 2 (20): before 30 → 50, after 30 → 80, before 40 → 120 ≥ 100.
	c := Seed(msgs, 2)
	require.Len(t, c, 1)
	assert.Equal(t, []int{0, 1, 2, 3}, members(c[0]))
	// seed 3 (30): before 20 → 50, after 120 refused (170 > 150), before 30
	// → 80, before 40 → 120.
	assert.Equal(t, []int{0, 1, 2, 3}, members(Seed(msgs, 3)[0]))
	// seed 4 is at Min and stays alone.
	assert.Equal(t, []int{4}, members(Seed(msgs, 4)[0]))
}

func TestSeedStopsWhenBothSidesRefuse(t *testing.T) {
	msgs := run(t, 140, 20, 140)
	assert.Equal(t, []int{1}, members(Seed(msgs, 1)[0]))
}

func TestNeighbouringSeedsGrowIntoTheSameMessage(t *testing.T) {
	msgs := run(t, 30, 30, 60)
	a, b := Seed(msgs, 0)[0], Seed(msgs, 1)[0]
	assert.Equal(t, []int{0, 1, 2}, members(a))
	assert.Equal(t, []int{0, 1, 2}, members(b))
	assert.Equal(t, a.Hash, b.Hash, "identity is the seed, not the text")
}

func TestOversizedSeedSplitsWithNeighbourOverlap(t *testing.T) {
	msgs := run(t, 20, 20, 20)
	line := strings.Repeat(" x", 299)
	msgs[1].Text = "@u001:" + line + "\n" + line
	msgs[1].Tokens = tokens.Count(msgs[1].Text)
	chunks := Seed(msgs, 1)
	require.Len(t, chunks, 2)
	assert.Equal(t, []int{0, 1}, members(chunks[0]))
	assert.Equal(t, []int{1, 2}, members(chunks[1]))
}

func TestUnavailableEncoderEmitsUnsplit(t *testing.T) {
	msgs := run(t, 300, 300)
	msgs[0].Tokens = -1
	chunks := Thread(msgs)
	require.Len(t, chunks, 1)
	assert.Equal(t, []int{0, 1}, members(chunks[0]))
	assert.Equal(t, []int{0}, members(Seed(msgs, 0)[0]))
}

func TestHashIsStableBLAKE3OfText(t *testing.T) {
	msgs := run(t, 50)
	a, b := Thread(msgs)[0], Thread(msgs)[0]
	assert.Equal(t, a.Hash, b.Hash)
	single := Thread([]Message{{TS: "1", Text: "@alice: hello", Tokens: 4}})[0]
	assert.Equal(t, "399aa34208c68982bddb1fc8623a8b69eea79e9c02fbe7c6f38a89bc1788e854", single.Hash)
}

func seq(from, to int) []int {
	out := make([]int, 0, to-from)
	for i := from; i < to; i++ {
		out = append(out, i)
	}
	return out
}
