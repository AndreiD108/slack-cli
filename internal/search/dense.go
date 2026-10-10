package search

import (
	"context"
	"errors"
	"maps"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// DenseLeg is the vector addon's retrieval; *vector.Addon implements it.
type DenseLeg interface {
	Dense(ctx context.Context, q vector.Query) (vector.Result, error)
}

// dense runs the dense leg and validates and sieves its hits like the
// lexical ones (no term test), plus a hash check: a vector embedded from
// older text is dropped even while the backlog is behind. With --all a hit
// must hold every term. footers says why the leg did not run, or that it
// sees only part of a rebuilding index; in semantic mode a leg that cannot
// run is a failure, and hits carry similarity scores.
func (s *Searcher) dense(ctx context.Context, db index.Querier, team, text string, p plan, limit int, sv *sieve,
	chunks map[int64]chunk, convs map[string]store.Conversation,
) (hits []Hit, capped bool, footers []wire.SearchFooter, err error) {
	if s.Dense == nil || !p.semantic() || p.conversations != nil && len(p.conversations) == 0 {
		return nil, false, nil, nil
	}
	tiers := p.vectorTiers()
	kinds := make([]string, 0, len(p.kinds))
	for _, k := range p.kindList() {
		kinds = append(kinds, string(k))
	}
	res, err := s.Dense.Dense(ctx, vector.Query{
		TeamID: team, Text: text, Tiers: tiers, Conversations: slices.Sorted(maps.Keys(p.conversations)),
		Kinds: kinds, Authors: p.authors, Since: p.since, Until: p.until, Limit: limit,
	})
	if err != nil {
		u := &vector.Unavailable{Reason: wire.SemanticDatabaseUnavailable, Message: err.Error()}
		errors.As(err, &u)
		if !p.keyword() {
			return nil, false, nil, unavailable(u)
		}
		return nil, false, []wire.SearchFooter{{
			Kind: wire.FooterSemanticUnavailable, Conversations: []string{}, Reason: u.Reason, Message: u.Message,
		}}, nil
	}
	if res.Changed {
		footers = append(footers, wire.SearchFooter{Kind: wire.FooterEmbedderChanged, Conversations: []string{}})
	}
	raw := make([]Hit, len(res.Hits))
	for i, h := range res.Hits {
		raw[i] = Hit{ChunkID: h.ChunkID, Hash: h.Hash}
	}
	// The vector row's tier is a copy that may lag; validating against each
	// searched tier keeps a hit whose conversation is in any of them now.
	// The monitoring tier is left out: its vectors are being deleted, and a
	// chunk that moved there must not surface through one that still exists.
	kept := map[int64]bool{}
	for _, tier := range p.tiers {
		if tier == store.TierMonitoring {
			continue
		}
		ok, err := s.validate(ctx, db, team, p, tier, raw, chunks, convs)
		if err != nil {
			return nil, false, nil, err
		}
		for _, h := range ok {
			kept[h.ChunkID] = true
		}
	}
	for _, h := range raw {
		if kept[h.ChunkID] {
			hits = append(hits, h)
		}
	}
	if p.all {
		if hits, err = holdingAll(ctx, db, team, p.terms, hits); err != nil {
			return nil, false, nil, err
		}
	}
	if hits, err = sv.keep(ctx, db, team, p, hits, false); err != nil {
		return nil, false, nil, err
	}
	if !p.keyword() {
		hits = similar(hits, res.Hits)
	}
	return hits, len(res.Hits) == limit, footers, nil
}

// similar scores a lone dense list for the knee: cosine similarity
// (1 − distance) relative to the best kept hit. A hit with no positive
// similarity is an unrelated vector and is dropped.
func similar(hits []Hit, found []vector.Hit) []Hit {
	sim := make(map[int64]float64, len(found))
	for _, h := range found {
		sim[h.ChunkID] = 1 - h.Distance
	}
	hits = slices.DeleteFunc(hits, func(h Hit) bool { return sim[h.ChunkID] <= 0 })
	best := 0.0
	for _, h := range hits {
		best = max(best, sim[h.ChunkID])
	}
	for i, h := range hits {
		hits[i].Score = sim[h.ChunkID] / best
	}
	return hits
}

// unavailable is --mode semantic's failure when the addon is configured but
// cannot answer: remote, since the cause is the daemon's, not the arguments.
func unavailable(u *vector.Unavailable) error {
	next := "retry shortly, or search without --mode"
	if u.Reason == wire.SemanticConfig || u.Reason == wire.SemanticEmbedderDimension {
		next = "search without --mode; the vector addon needs the fix details.message names"
	}
	return failure.New(failure.Remote, "--mode semantic did not run: the vector addon cannot answer ("+u.Reason+")", next).
		WithDetails(map[string]any{"reason": u.Reason, "message": u.Message})
}
