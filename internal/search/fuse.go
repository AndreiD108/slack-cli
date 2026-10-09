package search

import (
	"cmp"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/search/index"
)

// Hit is a candidate chunk in a ranked list, best first. Score is relative
// to the list's best (1 = best), so lists from different tables or engines
// are never compared raw.
type Hit struct {
	ChunkID int64
	Score   float64
	Hash    string // dense hits: the text hash the vector was embedded from
}

// RRF weights (08-search.md "Retrieval").
const (
	rrfK           = 60
	rrfWeightDense = 0.75
	rrfWeightLex   = 0.25
)

// relative turns one tier's bm25 candidates (lower is better, best first)
// into hits scored against that tier's best.
func relative(cands []index.Candidate) []Hit {
	out := make([]Hit, len(cands))
	for i, c := range cands {
		out[i] = Hit{ChunkID: c.ChunkID, Score: 1}
		if best := cands[0].Rank; best != 0 {
			out[i].Score = c.Rank / best
		}
	}
	return out
}

// interleave merges ranked lists by rank position: first of each list in
// argument order, then second of each, and so on.
func interleave(lists ...[]Hit) []Hit {
	var out []Hit
	for i := 0; ; i++ {
		added := false
		for _, l := range lists {
			if i < len(l) {
				out, added = append(out, l[i]), true
			}
		}
		if !added {
			return out
		}
	}
}

// Fuse combines the lexical list and the dense list into one list, best
// first, and returns the knee that trims it. Without dense hits the lexical
// list stands as it is. With both, weighted reciprocal rank fusion over rank
// positions orders the union; a chunk missing from a leg gets nothing from
// it.
func Fuse(lexical, dense []Hit) ([]Hit, Knee) {
	if len(dense) == 0 {
		return lexical, LexicalKnee
	}
	scores := map[int64]float64{}
	add := func(hits []Hit, weight float64) {
		for i, h := range hits {
			scores[h.ChunkID] += weight / float64(rrfK+i+1)
		}
	}
	add(dense, rrfWeightDense)
	add(lexical, rrfWeightLex)
	out := make([]Hit, 0, len(scores))
	best := 0.0
	for id, s := range scores {
		out = append(out, Hit{ChunkID: id, Score: s})
		best = max(best, s)
	}
	for i := range out {
		out[i].Score /= best
	}
	slices.SortFunc(out, func(a, b Hit) int {
		return cmp.Or(cmp.Compare(b.Score, a.Score), cmp.Compare(a.ChunkID, b.ChunkID))
	})
	return out, FusedKnee
}
