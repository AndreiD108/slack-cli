package search

import (
	"context"
	"errors"
	"maps"
	"slices"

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
// lexical ones (no term test), plus a hash check: a vector embedded from older text is dropped even
// while the backlog is behind. footers says why the leg did not run, or
// that it sees only part of a rebuilding index.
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
	if hits, err = sv.keep(ctx, db, team, p, hits, false); err != nil {
		return nil, false, nil, err
	}
	return hits, len(res.Hits) == limit, footers, nil
}
