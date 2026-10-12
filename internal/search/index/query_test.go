package index

import (
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestLexicalAppliesEveryFilter(t *testing.T) {
	f := newFixture(t)
	// Long enough that no message grows into a neighbour.
	big := func(lead string) string { return lead + " " + words(110) }
	f.add(
		post("C1", ts(1), "U1", big("apple")),
		post("C1", ts(2), "U2", big("apple banana")),
		post("C1", ts(3), "U1", big("cherry")),
		post("D1", ts(4), "U2", big("apple")),
		post("C2", ts(5), "U1", big("apple")),
	)
	f.drain()
	at := map[int64]string{}
	for _, conv := range []string{"C1", "C2", "D1"} {
		for _, c := range f.chunks(conv) {
			at[c.ID] = conv + "/" + c.Key[len(c.Key)-1:]
		}
	}
	search := func(q LexicalQuery) []string {
		t.Helper()
		q.TeamID = team
		if q.Tier == "" {
			q.Tier = store.TierJoined
		}
		if q.Limit == 0 {
			q.Limit = 10
		}
		got, err := Lexical(t.Context(), f.st.Reader(), q)
		require.NoError(t, err)
		out := []string{}
		for i, c := range got {
			if i > 0 {
				assert.GreaterOrEqual(t, c.Rank, got[i-1].Rank, "best first")
			}
			out = append(out, at[c.ChunkID])
		}
		return out
	}

	assert.ElementsMatch(t, []string{"C1/1", "C1/2", "D1/4"}, search(LexicalQuery{Terms: []string{"apple"}}))
	assert.ElementsMatch(t, []string{"C1/1", "C1/2", "C1/3", "D1/4"}, search(LexicalQuery{Terms: []string{"apple", "cherry"}}),
		"terms are alternatives")
	assert.Equal(t, []string{"C1/2"}, search(LexicalQuery{Terms: []string{"apple", "banana"}, All: true}), "All requires every term")
	assert.ElementsMatch(t, []string{"C1/1", "C1/2", "D1/4"}, search(LexicalQuery{Terms: []string{"apple"}, All: true}),
		"one term is the same under All")
	assert.Empty(t, search(LexicalQuery{Terms: []string{"apple", "cherry"}, All: true}))
	assert.Equal(t, []string{"C2/5"}, search(LexicalQuery{Tier: store.TierUnjoined, Terms: []string{"apple"}}))
	assert.Equal(t, []string{"D1/4"}, search(LexicalQuery{Terms: []string{"apple"}, Kinds: []store.Kind{store.KindDM}}))
	assert.ElementsMatch(t, []string{"C1/1", "C1/2"}, search(LexicalQuery{Terms: []string{"apple"}, Conversations: []string{"C1"}}))
	assert.ElementsMatch(t, []string{"C1/2", "D1/4"}, search(LexicalQuery{Terms: []string{"apple"}, Authors: []string{"U2"}}))
	assert.Equal(t, []string{"C1/2"}, search(LexicalQuery{Terms: []string{"apple"}, Since: ts(2), Until: ts(3)}))
	assert.Equal(t, []string{"C1/2"}, search(LexicalQuery{
		Terms: []string{"apple"}, Authors: []string{"U2"},
		Kinds: []store.Kind{store.KindChannel},
	}), "filters combine")
	assert.Len(t, search(LexicalQuery{Terms: []string{"apple"}, Limit: 1}), 1)

	for _, term := range []string{`cherry" OR "apple`, "apple*", "NEAR(apple", "-apple", "text:apple", "^apple"} {
		got := search(LexicalQuery{Terms: []string{term}, Conversations: []string{"C1"}})
		assert.NotContains(t, got, "C1/3", "%q is text, not query syntax", term)
	}
	assert.Empty(t, search(LexicalQuery{Terms: []string{`cherry" OR "apple`}}), "a quote cannot close the phrase")
	none, err := Lexical(t.Context(), f.st.Reader(), LexicalQuery{TeamID: team, Limit: 10})
	require.NoError(t, err)
	assert.Empty(t, none)
}

type captureQuery struct {
	Querier
	query string
	args  []any
}

func (c *captureQuery) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	c.query, c.args = query, args
	return c.Querier.QueryContext(ctx, query, args...)
}

func TestHistoricalLexicalPlanStartsWithFTS(t *testing.T) {
	f := newFixture(t)
	c := &captureQuery{Querier: f.st.Reader()}
	_, err := Lexical(t.Context(), c, LexicalQuery{TeamID: team, Terms: []string{"lantern"}, Since: ts(1), Until: ts(9), Limit: 100})
	require.NoError(t, err)
	rows, err := f.st.Reader().QueryContext(t.Context(), "EXPLAIN QUERY PLAN "+c.query, c.args...)
	require.NoError(t, err)
	defer func() { _ = rows.Close() }()
	var plan []string
	for rows.Next() {
		var id, parent, unused int
		var detail string
		require.NoError(t, rows.Scan(&id, &parent, &unused, &detail))
		plan = append(plan, detail)
	}
	require.NoError(t, rows.Err())
	require.GreaterOrEqual(t, len(plan), 2)
	assert.Contains(t, plan[0], "SCAN chunks_fts_joined VIRTUAL TABLE")
	assert.Contains(t, plan[1], "SEARCH c USING INTEGER PRIMARY KEY (rowid=?)")
	assert.NotContains(t, strings.Join(plan, "\n"), "chunks_time")
}

func TestPendingNamesConversationsWithQueuedChanges(t *testing.T) {
	f := newFixture(t)
	f.drain()
	f.add(post("C1", ts(1), "U1", "alpha"), post("D1", ts(2), "U2", "beta"))
	pending, err := Pending(t.Context(), f.st.Reader(), team)
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"C1": true, "D1": true}, pending)
	other, err := Pending(t.Context(), f.st.Reader(), "T2")
	require.NoError(t, err)
	assert.Empty(t, other, "scoped to the team")
	f.drain()
	pending, err = Pending(t.Context(), f.st.Reader(), team)
	require.NoError(t, err)
	assert.Empty(t, pending)
}
