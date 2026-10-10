package search

import (
	"cmp"
	"math"
	"slices"
)

// Knee bounds the knee cut on relative scores (each score divided by the
// best one, so the best is 1). Floor drops scores below it before the cut;
// the cut never rises above Ceiling; RescueFloor is the least score the
// rescue may bring back.
type Knee struct {
	Floor, Ceiling, RescueFloor float64
}

// Provisional bounds, to be tuned on a real archive (08-search.md open
// question): LexicalKnee trims relative bm25, FusedKnee relative RRF,
// DenseKnee relative cosine similarity (--mode semantic).
var (
	LexicalKnee = Knee{Floor: 0.1, Ceiling: 0.5, RescueFloor: 0.3}
	FusedKnee   = Knee{Floor: 0.1, Ceiling: 0.6, RescueFloor: 0.3}
	DenseKnee   = LexicalKnee
)

const (
	rescueFraction = 0.20
	rescueMax      = 25
)

// Trim returns the indices of scores the knee keeps, in input order.
// Scores are relative (higher is better) and need not be sorted: the cut is
// found on the sorted curve and applied by value. Two or fewer survivors of
// the floor, or an all-equal set, pass through. The rescue brings back the
// best ceil(20%) of the cut tail, at most 25, that reach RescueFloor.
func Trim(scores []float64, k Knee) []int {
	var kept []int
	for i, s := range scores {
		if s >= k.Floor {
			kept = append(kept, i)
		}
	}
	if len(kept) <= 2 {
		return kept
	}
	sorted := slices.Clone(kept)
	slices.SortStableFunc(sorted, func(a, b int) int { return cmp.Compare(scores[b], scores[a]) })
	curve := make([]float64, len(sorted))
	for i, idx := range sorted {
		curve[i] = scores[idx]
	}
	if curve[0] == curve[len(curve)-1] {
		return kept
	}
	cut := min(max(curve[kneeIndex(curve)], k.Floor), k.Ceiling)
	split := slices.IndexFunc(curve, func(s float64) bool { return s < cut })
	if split < 0 {
		return kept
	}
	rescue := min(int(math.Ceil(float64(len(curve)-split)*rescueFraction)), rescueMax)
	end := split
	for end < len(curve) && end-split < rescue && curve[end] >= k.RescueFloor {
		end++
	}
	keep := map[int]bool{}
	for _, idx := range sorted[:end] {
		keep[idx] = true
	}
	return slices.DeleteFunc(kept, func(i int) bool { return !keep[i] })
}

// kneeIndex is the position on a descending curve with the largest
// (1 − x) − y, x and y normalized to [0, 1]; the first wins a tie.
func kneeIndex(curve []float64) int {
	n := len(curve)
	lo, hi := curve[n-1], curve[0]
	best, bestGap := 0, math.Inf(-1)
	for i, s := range curve {
		x := float64(i) / float64(n-1)
		y := (s - lo) / (hi - lo)
		if gap := (1 - x) - y; gap > bestGap {
			best, bestGap = i, gap
		}
	}
	return best
}
