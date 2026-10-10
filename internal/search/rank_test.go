package search

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/search/index"
)

func TestTerms(t *testing.T) {
	cases := map[string]struct {
		query string
		want  []string
	}{
		"lowercase, stopwords, repeats": {"The Deploy failed, the DEPLOY", []string{"deploy", "failed"}},
		"stopwords only kept":           {"to be or not to be", []string{"not"}},
		"all stopwords":                 {"the of AND", []string{"the", "of", "and"}},
		"fts syntax is plain text":      {`foo" OR bar* NEAR(baz qux) ^col:x -y`, []string{"foo", "bar", "near", "baz", "qux", "col", "x", "y"}},
		"unicode letters":               {"Café ÜBER straße", []string{"café", "über", "straße"}},
		"digits kept":                   {"error 504 on v2", []string{"error", "504", "v2"}},
		"nothing to search":             {"!!! ---", nil},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, Terms(tc.query))
		})
	}
}

func TestTrim(t *testing.T) {
	k := Knee{Floor: 0.1, Ceiling: 0.5, RescueFloor: 0.3}
	cases := map[string]struct {
		scores []float64
		want   []int
	}{
		"two pass through":       {[]float64{1, 0.15}, []int{0, 1}},
		"floor applies first":    {[]float64{1, 0.05, 0.02}, []int{0}},
		"all equal pass through": {[]float64{1, 1, 1, 1}, []int{0, 1, 2, 3}},
		// knee at 0.2 (index 2); the tail's best, 0.18, is under the
		// rescue floor.
		"knee cut": {[]float64{1, 0.95, 0.2, 0.18, 0.15}, []int{0, 1, 2}},
		// the knee lands on 0.7, above the ceiling: the cut is clamped to
		// 0.5, so every score from 0.69 to 0.66 survives.
		"ceiling clamp": {[]float64{1, 0.7, 0.69, 0.68, 0.67, 0.66, 0.12, 0.11}, []int{0, 1, 2, 3, 4, 5}},
		// cut at 0.45 drops 0.4, 0.35, 0.34, 0.12, 0.11; ceil(20% of 5) = 1
		// rescued: 0.4, the best of the tail above the rescue floor.
		"rescue": {[]float64{1, 0.98, 0.97, 0.45, 0.4, 0.35, 0.34, 0.12, 0.11}, []int{0, 1, 2, 3, 4}},
		// unsorted input: kept by value, input order kept.
		"by value": {[]float64{0.2, 1, 0.18, 0.95, 0.15}, []int{0, 1, 3}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, Trim(tc.scores, k))
		})
	}
}

func TestTrimRescueCap(t *testing.T) {
	scores := []float64{1, 0.99, 0.45}
	for i := range 199 {
		scores = append(scores, 0.449-float64(i)*0.0007)
	}
	got := Trim(scores, Knee{Floor: 0.1, Ceiling: 0.5, RescueFloor: 0.3})
	assert.Len(t, got, 3+rescueMax, "cut at 0.45; ceil(20%% of 199) = 40 capped at 25")
}

func TestRelative(t *testing.T) {
	got := relative([]index.Candidate{{ChunkID: 1, Rank: -4}, {ChunkID: 2, Rank: -2}, {ChunkID: 3, Rank: -1}})
	assert.Equal(t, []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 2, Score: 0.5}, {ChunkID: 3, Score: 0.25}}, got)
}

func TestInterleave(t *testing.T) {
	joined := []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 2, Score: 0.5}, {ChunkID: 3, Score: 0.2}}
	unjoined := []Hit{{ChunkID: 10, Score: 1}}
	assert.Equal(t, []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 10, Score: 1}, {ChunkID: 2, Score: 0.5}, {ChunkID: 3, Score: 0.2}}, interleave(joined, unjoined))
	assert.Equal(t, joined, interleave(joined, nil))
}

func TestFuseLexicalOnly(t *testing.T) {
	lex := []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 2, Score: 0.4}}
	got, knee := Fuse(lex, nil)
	assert.Equal(t, lex, got)
	assert.Equal(t, LexicalKnee, knee)
}

func TestFuseTwoLegs(t *testing.T) {
	lex := []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 2, Score: 0.9}, {ChunkID: 3, Score: 0.5}}
	dense := []Hit{{ChunkID: 4, Score: 1}, {ChunkID: 2, Score: 0.8}}
	got, knee := Fuse(lex, dense)
	assert.Equal(t, FusedKnee, knee)
	ids := make([]int64, len(got))
	for i, h := range got {
		ids[i] = h.ChunkID
	}
	// 2: 0.75/62 + 0.25/62; 4: 0.75/61; 1: 0.25/61; 3: 0.25/63
	assert.Equal(t, []int64{2, 4, 1, 3}, ids)
	assert.InDelta(t, 1.0, got[0].Score, 1e-9)
	assert.InDelta(t, (0.75/61)/(1.0/62), got[1].Score, 1e-9)
}

func TestFuseDenseOnly(t *testing.T) {
	got, knee := Fuse(nil, []Hit{{ChunkID: 7}, {ChunkID: 3}})
	assert.Equal(t, FusedKnee, knee)
	require.Len(t, got, 2)
	assert.Equal(t, int64(7), got[0].ChunkID)
	assert.InDelta(t, 61.0/62, got[1].Score, 1e-9, "0.75/62 over 0.75/61")
}
