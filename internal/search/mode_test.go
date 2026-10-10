package search

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// resultTS lists every unit message ts in result order.
func resultTS(r wire.SearchResult) []string {
	out := []string{}
	for _, c := range r.Results {
		for _, w := range c.Weeks {
			for _, d := range w.Days {
				for _, u := range d.Units {
					out = append(out, tsOf(u.Messages)...)
				}
			}
		}
	}
	return out
}

// searchErr runs q and returns its failure.
func (f *fixture) searchErr(q wire.SearchQuery) *failure.Error {
	f.t.Helper()
	_, err := f.s.Search(f.t.Context(), f.sc, q)
	require.Error(f.t, err)
	return failure.From(err)
}

func TestKeywordModeSkipsDenseLeg(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("deploy")), post("C1", at(1, 10), "U2", long("rollout")))
	f.drain()
	d := &fakeDense{res: vector.Result{Hits: []vector.Hit{f.chunkOf("C1", at(1, 10))}}}
	f.s.Dense = d
	r := f.search(wire.SearchQuery{Query: "deploy", Mode: wire.SearchKeyword})
	assert.Equal(t, []string{at(0, 10)}, resultTS(r), "no dense-only chunk")
	assert.Empty(t, d.got.Text, "the dense leg never ran")

	d.err = &vector.Unavailable{Reason: wire.SemanticEmbedderUnavailable, Message: "down"}
	r = f.search(wire.SearchQuery{Query: "deploy", Mode: wire.SearchKeyword})
	assert.Equal(t, []wire.SearchFooter{}, r.Footers, "no addon footer in keyword mode")
	assert.Equal(t, wire.SearchOK, r.Status)
}

func TestSemanticModeSkipsLexicalLeg(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("deploy")), post("C1", at(1, 10), "U2", long("rollout")))
	f.drain()
	semantic := f.chunkOf("C1", at(1, 10))
	semantic.Distance = 0.3
	f.s.Dense = &fakeDense{res: vector.Result{Hits: []vector.Hit{semantic}}}
	r := f.search(wire.SearchQuery{Query: "deploy", Mode: wire.SearchSemantic})
	assert.Equal(t, []string{at(1, 10)}, resultTS(r), "the keyword hit is not retrieved")
}

func TestSemanticModeRefusals(t *testing.T) {
	f := newFixture(t)
	f.addAlerts(store.MonitoringOn)
	f.add(post("C3", at(0, 20), "U2", long("disk full")))
	f.drain()
	e := f.searchErr(wire.SearchQuery{Query: "disk", Mode: wire.SearchSemantic})
	assert.Equal(t, failure.Usage, e.Class, "no addon")
	assert.Contains(t, e.Message, "vector addon")

	f.s.Dense = &fakeDense{}
	for name, q := range map[string]wire.SearchQuery{
		"monitoring":         {Query: "disk", Mode: wire.SearchSemantic, Monitoring: true},
		"monitoring channel": {Query: "disk", Mode: wire.SearchSemantic, Channels: []string{"C3"}},
	} {
		e := f.searchErr(q)
		assert.Equal(t, failure.Usage, e.Class, name)
		assert.Contains(t, e.Message, "keyword only", name)
	}
	r := f.search(wire.SearchQuery{Query: "disk", Mode: wire.SearchSemantic, Channels: []string{"C3", "C1"}})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "a non-monitoring channel among them is searched")
	r = f.search(wire.SearchQuery{Query: "disk", Mode: wire.SearchKeyword, Monitoring: true})
	assert.Equal(t, []string{"C3"}, convIDs(r), "--mode keyword --monitoring is --monitoring")

	for reason, next := range map[string]string{
		wire.SemanticEmbedderUnavailable: "retry shortly",
		wire.SemanticValidating:          "retry shortly",
		wire.SemanticConfig:              "details.message",
	} {
		f.s.Dense = &fakeDense{err: &vector.Unavailable{Reason: reason, Message: "why"}}
		e := f.searchErr(wire.SearchQuery{Query: "deploy", Mode: wire.SearchSemantic})
		assert.Equal(t, failure.Remote, e.Class, reason)
		assert.Equal(t, map[string]any{"reason": reason, "message": "why"}, e.Details)
		assert.Contains(t, e.NextStep, next, reason)
	}
}

func TestSemanticModeScoresBySimilarity(t *testing.T) {
	f := newFixture(t)
	var hits []vector.Hit
	for i, dist := range []float64{0.2, 0.25, 0.3, 0.95, 0.97, 1.4} {
		f.add(post("C1", at(i, 10), "U2", long("text")))
		f.drain()
		h := f.chunkOf("C1", at(i, 10))
		h.Distance = dist
		hits = append(hits, h)
	}
	f.s.Dense = &fakeDense{res: vector.Result{Hits: hits}}
	r := f.search(wire.SearchQuery{Query: "meaning", Mode: wire.SearchSemantic})
	assert.Equal(t, []string{at(0, 10), at(1, 10), at(2, 10)}, resultTS(r),
		"similarities 0.06 and 0.04 of the best fall under the dense knee's floor")
	assert.Equal(t, 2, r.Dropped, "a negative similarity is no match, not a drop")

	r = f.search(wire.SearchQuery{Query: "meaning", Mode: wire.SearchSemantic, Limit: 10})
	assert.Equal(t, []string{at(0, 10), at(1, 10), at(2, 10)}, resultTS(r), "--limit does not lift the knee")
	r = f.search(wire.SearchQuery{Query: "meaning", Mode: wire.SearchSemantic, Limit: 1})
	assert.Equal(t, []string{at(0, 10)}, resultTS(r), "the nearest unit")
	assert.Equal(t, 4, r.Dropped, "2 under the knee, 2 units past --limit")

	for i := range hits {
		hits[i].Distance = 1
	}
	r = f.search(wire.SearchQuery{Query: "meaning", Mode: wire.SearchSemantic})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "no positive similarity")
}

func TestAllRequiresEveryTerm(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("deploy rollout")), post("C1", at(1, 10), "U2", long("deploy")),
		post("C1", at(2, 10), "U3", long("rollout")), post("C1", at(3, 10), "U2", long("rollout")),
		post("C1", at(4, 10), "U3", long("Déploy rollout")))
	f.drain()
	r := f.search(wire.SearchQuery{Query: "deploy rollout", All: true, Mode: wire.SearchKeyword})
	assert.ElementsMatch(t, []string{at(0, 10), at(4, 10)}, resultTS(r))

	var hits []vector.Hit
	for d := range 5 {
		hits = append(hits, f.chunkOf("C1", at(d, 10)))
	}
	f.s.Dense = &fakeDense{res: vector.Result{Hits: hits}}
	r = f.search(wire.SearchQuery{Query: "deploy rollout", All: true})
	assert.ElementsMatch(t, []string{at(0, 10), at(4, 10)}, resultTS(r), "dense chunks missing a term are dropped")
	r = f.search(wire.SearchQuery{Query: "rollout bob", All: true, Mode: wire.SearchSemantic})
	assert.ElementsMatch(t, []string{at(0, 10), at(3, 10)}, resultTS(r), "the rendered author name counts")
	r = f.search(wire.SearchQuery{Query: "deploy", All: true, Mode: wire.SearchSemantic})
	assert.ElementsMatch(t, []string{at(0, 10), at(1, 10), at(4, 10)}, resultTS(r), "one term still filters dense hits")
}

func TestAllMatchesAsTheIndexTokenizes(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("cộng rollout")))
	f.drain()
	f.s.Dense = &fakeDense{res: vector.Result{Hits: []vector.Hit{f.chunkOf("C1", at(0, 10))}}}
	for _, mode := range []string{wire.SearchKeyword, wire.SearchSemantic} {
		r := f.search(wire.SearchQuery{Query: "cong rollout", All: true, Mode: mode})
		assert.Equal(t, wire.SearchNoMatch, r.Status, "%s: the index keeps a letter with two diacritics", mode)
		r = f.search(wire.SearchQuery{Query: "cộng rollout", All: true, Mode: mode})
		assert.Equal(t, []string{at(0, 10)}, resultTS(r), mode)
	}
}
