package splitter

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/search/chunker/tokens"
)

var text = Limits{Min: 100, Target: 300, SplitAbove: 450}

func words(n int) string { return strings.Repeat(" x", n) }

func joined(pieces []Piece) string {
	var b strings.Builder
	for _, p := range pieces {
		b.WriteString(p.Text)
	}
	return b.String()
}

func TestAtOrBelowSplitAboveStaysWhole(t *testing.T) {
	in := words(450)
	require.Equal(t, 450, tokens.Count(in))
	assert.Equal(t, []Piece{{Text: in, Tokens: 450}}, Split(in, text))
}

func TestBlankLineRunsFirst(t *testing.T) {
	in := words(200) + "\n\n" + words(200) + "\n\n\n" + words(200)
	pieces := Split(in, text)
	require.Len(t, pieces, 2)
	assert.Equal(t, words(200)+"\n\n", pieces[0].Text, "cut nearest 300, earlier on a tie; delimiter stays left")
	assert.Equal(t, in, joined(pieces))
}

func TestUndersizedPieceFallsThroughToNewlines(t *testing.T) {
	lines := make([]string, 11)
	for i := range lines {
		lines[i] = words(50)
	}
	in := strings.Join(lines, "\n") + "\n\n" + words(20)
	pieces := Split(in, text)
	require.Len(t, pieces, 2)
	assert.True(t, strings.HasSuffix(pieces[0].Text, words(50)+"\n"), "cut on a single newline")
	assert.False(t, strings.HasSuffix(pieces[0].Text, "\n\n"))
	for _, p := range pieces {
		assert.GreaterOrEqual(t, p.Tokens, 100)
	}
	assert.Equal(t, in, joined(pieces))
}

func TestSpacesThenTokenCuts(t *testing.T) {
	in := words(900)
	pieces := Split(in, text)
	require.Len(t, pieces, 3)
	assert.Equal(t, in, joined(pieces))

	dense := strings.Repeat("é", 1000) + strings.Repeat("日本", 400)
	pieces = Split(dense, text)
	require.Greater(t, len(pieces), 2)
	assert.Equal(t, dense, joined(pieces))
	total := 0
	for _, p := range pieces {
		assert.True(t, utf8.ValidString(p.Text), "token cuts keep runes whole")
		total += p.Tokens
	}
	assert.Equal(t, tokens.Count(dense), total)
}

func TestNearestReservesBoundaries(t *testing.T) {
	// targets 300 and 600 both sit nearest boundary 1; the second cut must
	// leave a later boundary.
	assert.Equal(t, []int{1, 2}, Nearest([]int{0, 440, 460, 900}, 900, 3))
	assert.Equal(t, []int{1}, Nearest([]int{0, 200, 400, 600}, 600, 2), "tie goes to the earlier boundary")
}
