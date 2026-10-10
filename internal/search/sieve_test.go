package search

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/search/vector"
)

// shortRun stores short top-level messages: a join notice without the
// word, then two posts with it by different authors. Each seeds a chunk
// that grows over all three; it returns the chunk count.
func shortRun(f *fixture) int {
	f.add(post("C1", at(0, 10), "U2", "has joined the channel"),
		post("C1", at(0, 20), "U1", "the harbor crane is down"),
		post("C1", at(0, 30), "U3", "harbor team is on it"))
	f.drain()
	var n int
	require.NoError(f.t, f.st.Reader().QueryRow(`SELECT COUNT(*) FROM chunks c WHERE conversation_id = 'C1'
		AND (SELECT COUNT(*) FROM chunk_messages m WHERE m.chunk_id = c.id) = 3`).Scan(&n))
	var all int
	require.NoError(f.t, f.st.Reader().QueryRow(`SELECT COUNT(*) FROM chunks WHERE conversation_id = 'C1'`).Scan(&all))
	require.Equal(f.t, all, n, "every chunk holds all three")
	return n
}

func TestSieveDate(t *testing.T) {
	f := newFixture(t)
	n := shortRun(f)

	r := f.search(wire.SearchQuery{Query: "harbor", Until: at(0, 15)})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "the only message in the window has no query word")
	assert.Equal(t, n, r.Dropped)
	assert.True(t, r.Truncated)

	r = f.search(wire.SearchQuery{Query: "harbor", Since: at(0, 15)})
	assert.Equal(t, wire.SearchOK, r.Status)
	assert.Zero(t, r.Dropped)
}

func TestSieveUser(t *testing.T) {
	f := newFixture(t)
	n := shortRun(f)

	r := f.search(wire.SearchQuery{Query: "harbor", Users: []string{"bob"}})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "bob's message holds no query word")
	assert.Equal(t, n, r.Dropped)

	r = f.search(wire.SearchQuery{Query: "harbor joined", Users: []string{"bob"}})
	assert.Equal(t, wire.SearchOK, r.Status, "one of bob's messages holds a query word")

	r = f.search(wire.SearchQuery{Query: "crane", Users: []string{"Cy"}})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "Cy wrote in the chunk, but not the word")
}

func TestSieveDense(t *testing.T) {
	f := newFixture(t)
	n := shortRun(f)
	f.s.Dense = &fakeDense{res: vector.Result{Hits: []vector.Hit{f.chunkOf("C1", at(0, 10))}}}

	r := f.search(wire.SearchQuery{Query: "quay", Until: at(0, 15)})
	assert.Equal(t, wire.SearchOK, r.Status, "a dense hit needs only a member in the window")
	assert.Zero(t, r.Dropped, "quay is in no chunk")

	r = f.search(wire.SearchQuery{Query: "quay", Until: at(0, 5)})
	assert.Equal(t, wire.SearchNoMatch, r.Status, "no member in the window")
	assert.Equal(t, 1, r.Dropped)

	r = f.search(wire.SearchQuery{Query: "harbor", Until: at(0, 15)})
	assert.Equal(t, wire.SearchOK, r.Status, "the keyword leg drops it, the dense leg keeps it")
	assert.Equal(t, n-1, r.Dropped, "the chunks only the keyword leg found")
}

func TestSieveWords(t *testing.T) {
	p := plan{terms: []string{"cafe", "deploy"}}
	want := map[string]bool{"cafe": true, "deploy": true}
	for text, ok := range map[string]bool{
		"@Ana: we deploy today":   true,
		"@Ana: deployed":          false,
		"@Ana: Café at noon":      true,
		"@Ana: re-deploy, please": true,
		"@Ana: deploys":           false,
	} {
		assert.Equal(t, ok, p.admits(index.Member{Text: text}, want), text)
	}
}
