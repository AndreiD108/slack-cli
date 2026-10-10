package search

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
)

// fakeDense answers the dense leg with fixed hits or an error and records
// the query it got.
type fakeDense struct {
	res vector.Result
	err error
	got vector.Query
}

func (d *fakeDense) Dense(_ context.Context, q vector.Query) (vector.Result, error) {
	d.got = q
	return d.res, d.err
}

// chunkOf returns the id and hash of the chunk holding the message at ts.
func (f *fixture) chunkOf(conv, ts string) vector.Hit {
	f.t.Helper()
	var h vector.Hit
	require.NoError(f.t, f.st.Reader().QueryRow(`SELECT c.id, c.hash, c.tier FROM chunks c
		JOIN chunk_messages m ON m.chunk_id = c.id WHERE m.conversation_id = ? AND m.ts = ?`, conv, ts).
		Scan(&h.ChunkID, &h.Hash, &h.Tier))
	return h
}

func TestDenseOnlyHitIsFused(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("deploy")), post("C1", at(1, 10), "U2", long("rollout")))
	f.drain()
	semantic := f.chunkOf("C1", at(1, 10))
	both := f.chunkOf("C1", at(0, 10))
	d := &fakeDense{res: vector.Result{Hits: []vector.Hit{semantic, both}}}
	f.s.Dense = d

	r := f.search(wire.SearchQuery{Query: "deploy", Kinds: []string{"channel"}, Users: []string{"bob"}})
	require.Len(t, r.Results, 1)
	var got []string
	for _, day := range r.Results[0].Weeks[0].Days {
		for _, u := range day.Units {
			got = append(got, tsOf(u.Messages)...)
		}
	}
	assert.ElementsMatch(t, []string{at(0, 10), at(1, 10)}, got, "the dense-only chunk joins the keyword hit")
	assert.Equal(t, wire.SearchOK, r.Status)
	assert.Equal(t, "deploy", d.got.Text)
	assert.Equal(t, []string{"joined"}, d.got.Tiers)
	assert.Equal(t, []string{"channel"}, d.got.Kinds)
	assert.Equal(t, []string{"U2"}, d.got.Authors)
	assert.Equal(t, wire.DefaultSearchLimit, d.got.Limit)
}

func TestDenseHitsValidated(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("alpha")), post("C1", at(1, 10), "U2", long("beta")),
		post("C2", at(2, 10), "U2", long("gamma")), post("C1", at(3, 10), "U2", long("delta")))
	f.drain()
	stale := f.chunkOf("C1", at(1, 10))
	stale.Hash = "0000"
	unjoined := f.chunkOf("C2", at(2, 10))
	unjoined.Tier = "joined" // the vector row's copy lags a tier change
	edited := f.chunkOf("C1", at(3, 10))
	f.add(post("C1", at(3, 10), "U2", long("delta edited")))
	f.s.Dense = &fakeDense{res: vector.Result{Hits: []vector.Hit{
		{ChunkID: 99999, Hash: "x"}, stale, unjoined, edited, f.chunkOf("C1", at(0, 10)),
	}}}

	r := f.search(wire.SearchQuery{Query: "nothing matches this"})
	require.Len(t, r.Results, 1)
	units := r.Results[0].Weeks[0].Days
	require.Len(t, units, 1, "gone, re-hashed, unjoined, and edited chunks are dropped")
	assert.Equal(t, []string{at(0, 10)}, tsOf(units[0].Units[0].Messages))
}

func TestDenseFooters(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("deploy")))
	f.drain()
	for reason, d := range map[string]*fakeDense{
		wire.SemanticValidating:          {err: &vector.Unavailable{Reason: wire.SemanticValidating, Message: "checking"}},
		wire.SemanticDatabaseMissing:     {err: &vector.Unavailable{Reason: wire.SemanticDatabaseMissing, Message: "create it"}},
		wire.SemanticEmbedderUnavailable: {err: &vector.Unavailable{Reason: wire.SemanticEmbedderUnavailable, Message: "down"}},
	} {
		f.s.Dense = d
		r := f.search(wire.SearchQuery{Query: "deploy"})
		assert.Len(t, r.Results, 1, reason)
		assert.Equal(t, wire.SearchDegraded, r.Status, reason)
		require.Len(t, r.Footers, 1, reason)
		assert.Equal(t, wire.FooterSemanticUnavailable, r.Footers[0].Kind)
		assert.Equal(t, reason, r.Footers[0].Reason)
		assert.Equal(t, []string{}, r.Footers[0].Conversations)
	}

	f.s.Dense = &fakeDense{res: vector.Result{Changed: true}}
	r := f.search(wire.SearchQuery{Query: "deploy"})
	assert.Equal(t, []wire.SearchFooter{{Kind: wire.FooterEmbedderChanged, Conversations: []string{}}}, r.Footers)
	assert.Equal(t, wire.SearchDegraded, r.Status)

	f.s.Dense = nil
	r = f.search(wire.SearchQuery{Query: "deploy"})
	assert.Equal(t, []wire.SearchFooter{}, r.Footers, "addon off: no footer")
	assert.Equal(t, wire.SearchOK, r.Status)
}

func TestDenseCapped(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U2", long("deploy")), post("C1", at(1, 10), "U2", long("rollout")))
	f.drain()
	f.s.Dense = &fakeDense{res: vector.Result{Hits: slices.Repeat([]vector.Hit{f.chunkOf("C1", at(1, 10))}, wire.DefaultSearchLimit)}}
	r := f.search(wire.SearchQuery{Query: "unmatched", Limit: 1})
	assert.Equal(t, []string{"dense"}, r.RetrievalCapped, "the dense leg returned its full count")
	assert.True(t, r.Truncated)
}
