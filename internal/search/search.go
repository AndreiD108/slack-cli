package search

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/foreground"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Searcher answers searches over one store.
type Searcher struct {
	Reads    *reads.Reader
	Dense    DenseLeg // nil: the vector addon is off
	Priority *foreground.Gate
	Log      *slog.Logger
}

// Search runs q for the login in sc: retrieve per leg, validate, sieve,
// fuse, trim with the knee, optionally bias by date, group, keep the best units,
// and report how far the searched conversations can be trusted.
func (s *Searcher) Search(ctx context.Context, sc reads.Scope, q wire.SearchQuery) (_ wire.SearchResult, err error) {
	start := time.Now()
	release := s.Priority.Begin(ctx)
	defer release()
	timing := searchTiming{start: start, mode: q.Mode}
	if timing.mode == "" {
		timing.mode = wire.SearchHybrid
	}
	timing.next("plan")
	defer func() { timing.finish(ctx, s.Log, err) }()
	p, err := s.plan(ctx, sc, q)
	if err != nil {
		return wire.SearchResult{}, err
	}
	dateSort := q.Sort == wire.SearchNewest || q.Sort == wire.SearchOldest
	limit := wire.DefaultSearchLimit
	if dateSort {
		limit = dateCandidateLimit
	}
	out := wire.SearchResult{Tiers: p.tierList(), Results: []wire.SearchConversation{}, RetrievalCapped: []string{}}
	chunks := map[int64]chunk{}
	convs := map[string]store.Conversation{}
	// One snapshot for retrieval and the revision check: the index keeps a
	// chunk's id when it rewrites it, so a later read could validate a
	// rewritten chunk that no longer matches.
	tx, err := s.Reads.Store.Reader().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return wire.SearchResult{}, fmt.Errorf("begin search snapshot: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	sv := newSieve()
	timing.next("lexical")
	lexical, capped, err := s.lexical(ctx, tx, sc.TeamID, p, limit, sv, chunks, convs)
	if err != nil {
		return wire.SearchResult{}, err
	}
	if capped {
		out.RetrievalCapped = append(out.RetrievalCapped, "lexical")
	}
	timing.next("dense")
	dense, capped, addon, err := s.dense(ctx, tx, sc.TeamID, q.Query, p, limit, sv, chunks, convs)
	if err != nil {
		return wire.SearchResult{}, err
	}
	if capped {
		out.RetrievalCapped = append(out.RetrievalCapped, "dense")
	}
	timing.next("rank")
	fused, knee := dense, DenseKnee
	if p.keyword() {
		fused, knee = Fuse(lexical, dense)
	}
	out.Dropped = sv.dropped(fused)
	if !dateSort && len(fused) > limit {
		out.Dropped, fused = out.Dropped+len(fused)-limit, fused[:limit]
	}
	scores := make([]float64, len(fused))
	for i, h := range fused {
		scores[i] = h.Score
	}
	keep := Trim(scores, knee)
	out.Dropped += len(fused) - len(keep)
	kept := make([]Hit, len(keep))
	for i, k := range keep {
		kept[i] = fused[k]
	}
	resultLimit := q.Limit
	if dateSort {
		timing.next("date")
		var dropped int
		kept, dropped, err = sv.dateRank(ctx, tx, sc.TeamID, p, kept, lexical, q.Sort)
		if err != nil {
			return wire.SearchResult{}, err
		}
		out.Dropped += dropped
		if resultLimit == 0 || resultLimit > wire.DefaultSearchLimit {
			resultLimit = wire.DefaultSearchLimit
		}
	}
	_ = tx.Rollback()
	timing.next("group")
	results, left, err := s.group(ctx, sc, kept, chunks, convs, resultLimit)
	if err != nil {
		return wire.SearchResult{}, err
	}
	out.Dropped += left
	out.Results = append(out.Results, results...)
	out.Truncated = out.Dropped > 0 || len(out.RetrievalCapped) > 0
	timing.next("freshness")
	if err := s.outcome(ctx, sc, p, addon, &out); err != nil {
		return wire.SearchResult{}, err
	}
	out.QueryDurationMS = time.Since(start).Milliseconds()
	return out, nil
}

// lexical runs the lexical leg on each searched tier, validates and sieves
// each list, and interleaves them by rank position. capped is true when a
// tier returned its full candidate count.
func (s *Searcher) lexical(ctx context.Context, tx index.Querier, team string, p plan, limit int, sv *sieve,
	chunks map[int64]chunk, convs map[string]store.Conversation,
) (hits []Hit, capped bool, err error) {
	if !p.keyword() || p.conversations != nil && len(p.conversations) == 0 {
		return nil, false, nil
	}
	var lists [][]Hit
	for _, tier := range p.tiers {
		cands, err := index.Lexical(ctx, tx, index.LexicalQuery{
			TeamID: team, Tier: tier, Terms: p.terms, All: p.all, Conversations: slices.Sorted(maps.Keys(p.conversations)),
			Kinds: p.kindList(), Authors: p.authors, Since: p.since, Until: p.until, Limit: limit,
		})
		if err != nil {
			return nil, false, err
		}
		capped = capped || len(cands) == limit
		raw := make([]Hit, len(cands))
		for i, c := range cands {
			raw[i] = Hit{ChunkID: c.ChunkID}
		}
		kept, err := s.validate(ctx, tx, team, p, []store.Tier{tier}, raw, chunks, convs)
		if err != nil {
			return nil, false, err
		}
		if kept, err = sv.keep(ctx, tx, team, p, kept, true); err != nil {
			return nil, false, err
		}
		lists = append(lists, rescore(kept, cands))
	}
	return interleave(lists...), capped, nil
}

// rescore gives the kept hits their bm25 scores relative to the best kept.
func rescore(kept []Hit, cands []index.Candidate) []Hit {
	rank := make(map[int64]float64, len(cands))
	for _, c := range cands {
		rank[c.ChunkID] = c.Rank
	}
	valid := make([]index.Candidate, len(kept))
	for i, h := range kept {
		valid[i] = index.Candidate{ChunkID: h.ChunkID, Rank: rank[h.ChunkID]}
	}
	return relative(valid)
}

// outcome sets status, footers, and freshness. Addon footers from the
// dense leg follow the freshness footers.
func (s *Searcher) outcome(ctx context.Context, sc reads.Scope, p plan, addon []wire.SearchFooter,
	out *wire.SearchResult,
) error {
	out.Footers = []wire.SearchFooter{}
	var err error
	if sc.SyncOff != "" {
		out.Freshness, err = s.Reads.Present(ctx, sc)
		out.Footers = append(out.Footers, wire.SearchFooter{Kind: wire.FooterSyncOff, Reason: sc.SyncOff})
	} else {
		err = s.hydrating(ctx, sc, p, out)
	}
	if err != nil {
		return err
	}
	out.Footers = append(out.Footers, addon...)
	switch {
	case len(out.Results) == 0:
		out.Status = wire.SearchNoMatch
	case len(out.Footers) > 0:
		out.Status = wire.SearchDegraded
	default:
		out.Status = wire.SearchOK
	}
	return nil
}

// hydrating sets the hydrating footer, naming the scope's conversations
// whose history is still being fetched or whose index work is queued, and
// the blocks of hydrating conversations: one per result conversation, and
// one summary for those a filter named without a result (with no results,
// the whole scope).
func (s *Searcher) hydrating(ctx context.Context, sc reads.Scope, p plan, out *wire.SearchResult) error {
	scope, err := s.scope(ctx, sc.TeamID, p)
	if err != nil {
		return err
	}
	pending, err := index.Pending(ctx, s.Reads.Store.Reader(), sc.TeamID)
	if err != nil {
		return err
	}
	fresh, err := s.Reads.Freshness(ctx, sc, scope)
	if err != nil {
		return err
	}
	var ids []string
	for _, c := range scope {
		if pending[c.ID] || fresh[c.ID].State == wire.FreshHydrating {
			ids = append(ids, c.ID)
		}
	}
	hit, rest := shown(scope, p, out.Results)
	var blocks, others []wire.Freshness
	for _, id := range hit {
		blocks = append(blocks, fresh[id])
	}
	for _, id := range rest {
		if fresh[id].State == wire.FreshHydrating {
			others = append(others, fresh[id])
		}
	}
	if len(others) > 0 {
		blocks = append(blocks, reads.SummarizeFreshness(others))
	}
	if out.Freshness, err = s.Reads.Present(ctx, sc, blocks...); err != nil {
		return err
	}
	if len(ids) > 0 {
		out.Footers = append(out.Footers, wire.SearchFooter{
			Kind: wire.FooterHydrating, Count: len(ids), Conversations: ids[:min(len(ids), wire.FooterConversationsCap)],
		})
	}
	return nil
}

// scope lists the conversations the plan searches.
func (s *Searcher) scope(ctx context.Context, team string, p plan) ([]store.Conversation, error) {
	if p.conversations != nil && len(p.conversations) == 0 {
		return nil, nil
	}
	rows, err := s.Reads.Store.Conversations(ctx, team, store.ConversationFilter{
		IDs: slices.Sorted(maps.Keys(p.conversations)), Kinds: p.kindList(),
	})
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(rows, func(c store.Conversation) bool { return !p.allows(c) }), nil
}

// shown lists the conversations freshness reports on: hit, the result
// conversations in order, and rest, the named filter conversations without
// a result; with no results, rest is the whole scope.
func shown(scope []store.Conversation, p plan, results []wire.SearchConversation) (hit, rest []string) {
	if len(results) == 0 {
		for _, c := range scope {
			rest = append(rest, c.ID)
		}
		return nil, rest
	}
	for _, r := range results {
		hit = append(hit, r.Conversation)
	}
	for _, c := range p.named {
		if !slices.Contains(hit, c.ID) && !slices.Contains(rest, c.ID) {
			rest = append(rest, c.ID)
		}
	}
	return hit, rest
}
