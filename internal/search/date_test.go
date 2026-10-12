package search

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestDateRankRelativeBonusAndTies(t *testing.T) {
	for _, order := range []string{wire.SearchNewest, wire.SearchOldest} {
		t.Run(order, func(t *testing.T) {
			sv := newSieve()
			// All timestamps are years old; age today must not reduce the bonus.
			sv.members = map[int64][]index.Member{
				1: {{TS: at(-1200, 0)}}, 2: {{TS: at(-1100, 0)}},
				3: {{TS: at(-1100, 0)}}, 4: {{TS: at(-1000, 0)}},
			}
			hits := []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 2, Score: 1}, {ChunkID: 3, Score: 1}, {ChunkID: 4, Score: 0.5}}
			got, dropped, err := sv.dateRank(t.Context(), nil, team, plan{}, hits, nil, order)
			require.NoError(t, err)
			assert.Zero(t, dropped)
			if order == wire.SearchNewest {
				assert.Equal(t, []int64{2, 3, 1, 4}, hitIDs(got))
				assert.InDelta(t, 1.15, got[0].Score, 1e-9)
				assert.InDelta(t, 0.65, got[3].Score, 1e-9)
			} else {
				assert.Equal(t, []int64{1, 2, 3, 4}, hitIDs(got))
				assert.InDelta(t, 1.3, got[0].Score, 1e-9)
			}
		})
	}
	sv := newSieve()
	sv.members = map[int64][]index.Member{1: {{TS: at(-1000, 0)}}, 2: {{TS: at(-1000, 0)}}}
	hits := []Hit{{ChunkID: 2, Score: 1}, {ChunkID: 1, Score: 1}}
	got, _, err := sv.dateRank(t.Context(), nil, team, plan{}, slices.Clone(hits), nil, wire.SearchNewest)
	require.NoError(t, err)
	assert.Equal(t, hits, got, "one distinct date adds no bonus and preserves relevance ties")
}

func hitIDs(hits []Hit) []int64 {
	ids := make([]int64, len(hits))
	for i, h := range hits {
		ids[i] = h.ChunkID
	}
	return ids
}

func TestDateRankUsesEligibleMatchingMembers(t *testing.T) {
	sv := newSieve()
	sv.members = map[int64][]index.Member{
		1: {
			{TS: at(-1200, 0), Author: "U1", Text: "deploy"},
			{TS: at(-1100, 0), Author: "U1", Text: "deploy"},
			{TS: at(-1000, 0), Author: "U2", Text: "deploy"},
			{TS: at(-950, 0), Author: "U1", Text: "other topic"},
			{TS: at(-800, 0), Author: "U1", Text: "deploy"},
		},
		2: {{TS: at(-1050, 0), Author: "U1", Text: "deploy"}},
	}
	p := plan{terms: []string{"deploy"}, authors: []string{"U1"}, since: at(-1150, 0), until: at(-900, 0)}
	hits := []Hit{{ChunkID: 1, Score: 1}, {ChunkID: 2, Score: 1}}
	for _, tc := range []struct {
		order   string
		lexical bool
		want    []int64
	}{
		{wire.SearchNewest, true, []int64{2, 1}},
		{wire.SearchOldest, true, []int64{1, 2}},
		{wire.SearchNewest, false, []int64{1, 2}},
	} {
		var lex []Hit
		if tc.lexical {
			lex = hits
		}
		got, _, err := sv.dateRank(t.Context(), nil, team, p, slices.Clone(hits), lex, tc.order)
		require.NoError(t, err)
		assert.Equal(t, tc.want, hitIDs(got))
	}
}

func TestDateSearchExpandsBeforeSelectionAndCapsPassages(t *testing.T) {
	f := newFixture(t)
	var msgs []store.Message
	for i := 0; i < 130; i++ {
		msgs = append(msgs, post("C1", at(-1300+i, 10), "U1", long("lantern")))
	}
	f.add(msgs...)
	f.drain()
	q := wire.SearchQuery{Query: "lantern", Mode: wire.SearchKeyword, Limit: 1}
	base := f.search(q)
	q.Sort = wire.SearchRelevance
	explicit := f.search(q)
	base.QueryDurationMS, explicit.QueryDurationMS = 0, 0
	assert.Equal(t, base, explicit)
	assert.Equal(t, at(-1300, 10), resultUnits(base)[0].Messages[0].TS)
	q.Sort = wire.SearchNewest
	newest := f.search(q)
	assert.Equal(t, at(-1171, 10), resultUnits(newest)[0].Messages[0].TS, "rank 130 must compete before output selection")
	q.Sort = wire.SearchOldest
	assert.Equal(t, at(-1300, 10), resultUnits(f.search(q))[0].Messages[0].TS)
	for _, limit := range []int{0, 1000} {
		q.Limit = limit
		assert.Len(t, resultUnits(f.search(q)), 100)
	}
}

func TestDateSearchLimitsAfterMerging(t *testing.T) {
	f := newFixture(t)
	var msgs []store.Message
	for i := 0; i < 110; i++ {
		msgs = append(msgs, post("C1", at(-1000, i), "U1", long("lantern")))
	}
	msgs = append(msgs, post("C1", at(-1100, 0), "U1", long("lantern")))
	f.add(msgs...)
	f.drain()
	r := f.search(wire.SearchQuery{Query: "lantern", Mode: wire.SearchKeyword, Sort: wire.SearchNewest, Limit: 2})
	assert.Len(t, resultUnits(r), 2, "110 adjacent matching chunks form only one passage")
}

func TestDateSearchUsesReplyNotParentOrPadding(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(-1200, 0), "U1", "background"), reply("C1", at(-1200, 0), at(-1000, 0), "U1", "lantern"),
		reply("C1", at(-1200, 0), at(-900, 0), "U1", "unrelated"),
		post("P1", at(-1190, 0), "U1", "background"), reply("P1", at(-1190, 0), at(-1050, 0), "U1", "lantern"),
		reply("P1", at(-1190, 0), at(-850, 0), "U1", "unrelated"))
	f.drain()
	f.s.Dense = &fakeDense{res: vector.Result{Hits: []vector.Hit{
		f.chunkOf("P1", at(-1050, 0)), f.chunkOf("C1", at(-1000, 0)),
	}}}
	for _, mode := range []string{wire.SearchKeyword, wire.SearchHybrid} {
		q := wire.SearchQuery{Query: "lantern", Mode: mode, Sort: wire.SearchNewest, Limit: 1}
		assert.Equal(t, []string{"C1"}, convIDs(f.search(q)), mode)
		q.Sort = wire.SearchOldest
		assert.Equal(t, []string{"P1"}, convIDs(f.search(q)), mode)
	}
}

func TestDateSearchDenseBudgetAndRelevanceCut(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(-1200, 0), "U1", "rollout"), post("P1", at(-1100, 0), "U1", "launch"), post("D1", at(-1000, 0), "U1", "unrelated"))
	f.drain()
	a, b, c := f.chunkOf("C1", at(-1200, 0)), f.chunkOf("P1", at(-1100, 0)), f.chunkOf("D1", at(-1000, 0))
	a.Distance, b.Distance, c.Distance = 0.1, 0.15, 0.95
	d := &fakeDense{res: vector.Result{Hits: []vector.Hit{a, b, c}}}
	f.s.Dense = d
	q := wire.SearchQuery{Query: "deploy", Mode: wire.SearchSemantic, Sort: wire.SearchNewest, Limit: 1}
	assert.Equal(t, []string{"P1"}, convIDs(f.search(q)))
	assert.Equal(t, 5000, d.got.Limit)
	q.Sort = wire.SearchOldest
	assert.Equal(t, []string{"C1"}, convIDs(f.search(q)))
	q.Sort = wire.SearchRelevance
	assert.Equal(t, []string{"C1"}, convIDs(f.search(q)))
	assert.Equal(t, 100, d.got.Limit)
}

func resultUnits(r wire.SearchResult) []wire.SearchUnit {
	var out []wire.SearchUnit
	for _, c := range r.Results {
		for _, w := range c.Weeks {
			for _, d := range w.Days {
				out = append(out, d.Units...)
			}
		}
	}
	return out
}
