package search

import (
	"cmp"
	"context"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/index"
)

const dateCandidateLimit = 5000

// dateRank biases relevance by at most 30%, using the relative rank of distinct
// eligible timestamps. It runs after the relevance cut, inside the retrieval snapshot.
func (sv *sieve) dateRank(ctx context.Context, db index.Querier, team string, p plan, hits, lexical []Hit, order string) ([]Hit, int, error) {
	if err := sv.load(ctx, db, team, p, hits); err != nil {
		return nil, 0, err
	}
	lex := make(map[int64]bool, len(lexical))
	for _, h := range lexical {
		lex[h.ChunkID] = true
	}
	terms := make(map[string]bool, len(p.terms))
	for _, t := range p.terms {
		terms[fold(t)] = true
	}
	dates := make(map[int64]string, len(hits))
	var distinct []string
	for _, h := range hits {
		var want map[string]bool
		// A hit in both legs uses its lexical matching messages, not unrelated replies.
		if lex[h.ChunkID] {
			want = terms
		}
		date := ""
		for _, m := range sv.members[h.ChunkID] {
			if !p.admits(m, want) {
				continue
			}
			if date == "" || order == wire.SearchNewest && m.TS > date || order == wire.SearchOldest && m.TS < date {
				date = m.TS
			}
		}
		if date != "" {
			dates[h.ChunkID] = date
			distinct = append(distinct, date)
		}
	}
	n := len(hits)
	hits = slices.DeleteFunc(hits, func(h Hit) bool { return dates[h.ChunkID] == "" })
	slices.Sort(distinct)
	distinct = slices.Compact(distinct)
	if len(distinct) > 1 {
		preference := make(map[string]float64, len(distinct))
		for i, date := range distinct {
			rank := float64(i) / float64(len(distinct)-1)
			if order == wire.SearchOldest {
				rank = 1 - rank
			}
			preference[date] = rank
		}
		for i := range hits {
			hits[i].Score *= 1 + 0.30*preference[dates[hits[i].ChunkID]]
		}
	}
	slices.SortStableFunc(hits, func(a, b Hit) int { return cmp.Compare(b.Score, a.Score) })
	return hits, n - len(hits), nil
}
