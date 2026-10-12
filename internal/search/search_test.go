package search

import (
	"cmp"
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/search/index"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestSearchScopeAndUnjoined(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("deploy")), post("C2", at(0, 20), "U2", long("deploy")))
	f.drain()

	r := f.search(wire.SearchQuery{Query: "deploy"})
	assert.Equal(t, []string{"C1"}, convIDs(r), "default scope leaves the unjoined tier out")
	assert.Equal(t, wire.SearchOK, r.Status)
	assert.Equal(t, []wire.SearchFooter{}, r.Footers)

	r = f.search(wire.SearchQuery{Query: "deploy", IncludeUnjoined: true})
	assert.ElementsMatch(t, []string{"C1", "C2"}, convIDs(r))

	r = f.search(wire.SearchQuery{Query: "deploy", Channels: []string{"#random"}})
	assert.Equal(t, []string{"C2"}, convIDs(r), "a named unjoined channel is searched without the flag")
}

func TestSearchTierScoresDiffer(t *testing.T) {
	f := newFixture(t)
	same := long("deploy")
	f.add(post("C1", at(0, 10), "U2", same), post("C1", at(1, 10), "U2", long("deploy deploy")),
		post("C1", at(2, 10), "U2", long("other")), post("C2", at(0, 10), "U2", same))
	f.drain()
	q := index.LexicalQuery{TeamID: team, Terms: []string{"deploy"}, Limit: 10}
	q.Tier = store.TierJoined
	joined, err := index.Lexical(t.Context(), f.st.Reader(), q)
	require.NoError(t, err)
	q.Tier = store.TierUnjoined
	unjoined, err := index.Lexical(t.Context(), f.st.Reader(), q)
	require.NoError(t, err)
	require.Len(t, unjoined, 1)
	var sameJoined float64
	for _, c := range joined {
		var text string
		require.NoError(t, f.st.Reader().QueryRow("SELECT text FROM chunks WHERE id = ?", c.ChunkID).Scan(&text))
		if text == "@bob: "+same {
			sameJoined = c.Rank
		}
	}
	require.NotZero(t, sameJoined)
	assert.NotEqual(t, sameJoined, unjoined[0].Rank, "each table scores with its own statistics")
}

func TestSearchFilters(t *testing.T) {
	f := newFixture(t)
	f.add(
		post("C1", at(0, 10), "U1", long("rollout alpha")),
		post("C1", at(1, 10), "U2", long("rollout beta")),
		post("P1", at(2, 10), "U2", long("rollout gamma")),
		post("D1", at(3, 10), "U2", long("rollout delta")),
		post("G1", at(4, 10), "U3", long("rollout epsilon")),
	)
	f.drain()
	cases := map[string]struct {
		q    wire.SearchQuery
		want []string
	}{
		"channel by name":         {wire.SearchQuery{Channels: []string{"general"}}, []string{"C1"}},
		"channels are alternates": {wire.SearchQuery{Channels: []string{"#general", "P1"}}, []string{"C1", "P1"}},
		"user":                    {wire.SearchQuery{Users: []string{"bob"}}, []string{"C1", "P1", "D1"}},
		"kinds":                   {wire.SearchQuery{Kinds: []string{"dm", "group_dm"}}, []string{"D1", "G1"}},
		"dm with cy":              {wire.SearchQuery{DMs: []string{"cy"}}, []string{"G1"}},
		"dm with bob":             {wire.SearchQuery{DMs: []string{"bob"}}, []string{"D1", "G1"}},
		"since":                   {wire.SearchQuery{Since: at(2, 0)}, []string{"P1", "D1", "G1"}},
		"until":                   {wire.SearchQuery{Until: at(1, 59)}, []string{"C1"}},
		"since and until":         {wire.SearchQuery{Since: at(1, 0), Until: at(3, 0)}, []string{"C1", "P1"}},
		"flags combine with AND":  {wire.SearchQuery{Users: []string{"bob"}, Kinds: []string{"private", "dm"}}, []string{"P1", "D1"}},
		"empty intersection":      {wire.SearchQuery{Channels: []string{"general"}, DMs: []string{"bob"}}, []string{}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			tc.q.Query = "rollout"
			assert.ElementsMatch(t, tc.want, convIDs(f.search(tc.q)))
		})
	}
	r := f.search(wire.SearchQuery{Query: "rollout", Channels: []string{"general"}, Users: []string{"ana"}})
	require.Len(t, r.Results, 1)
	assert.Equal(t, []string{at(0, 10)}, tsOf(r.Results[0].Weeks[0].Days[0].Units[0].Messages))
}

func TestSearchErrors(t *testing.T) {
	f := newFixture(t)
	f.write(func(tx *store.TeamTx) error { return tx.UpsertUser(store.User{ID: "U4", Name: "dee"}) })
	cases := map[string]struct {
		q     wire.SearchQuery
		class failure.Class
	}{
		"unknown channel": {wire.SearchQuery{Channels: []string{"#nope"}}, failure.NotFound},
		"unknown user":    {wire.SearchQuery{Users: []string{"nobody"}}, failure.NotFound},
		"no dm with dee":  {wire.SearchQuery{DMs: []string{"dee"}}, failure.NotFound},
		"bad kind":        {wire.SearchQuery{Kinds: []string{"forum"}}, failure.Usage},
		"no words":        {wire.SearchQuery{Query: "!!! ---"}, failure.Usage},
		"unnormalized ts": {wire.SearchQuery{Since: "2026-10-05"}, failure.Usage},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			if tc.q.Query == "" {
				tc.q.Query = "x"
			}
			_, err := f.s.Search(t.Context(), f.sc, tc.q)
			require.Error(t, err)
			assert.Equal(t, tc.class, failure.From(err).Class)
		})
	}
}

func TestSearchValidation(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("kettle")), post("C1", at(1, 10), "U1", long("teapot")),
		post("P1", at(0, 10), "U1", long("saucer")))
	f.drain()

	f.add(post("C1", at(0, 10), "U1", long("edited")))
	r := f.search(wire.SearchQuery{Query: "kettle"})
	assert.Empty(t, r.Results, "a chunk built before an edit is not trusted")
	assert.Contains(t, r.Footers, wire.SearchFooter{Kind: wire.FooterHydrating, Count: 1, Conversations: []string{"C1"}},
		"queued index work marks the conversation hydrating")

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.DeleteMessage("P1", at(0, 10), "")
		return err
	})
	assert.Empty(t, f.search(wire.SearchQuery{Query: "saucer"}).Results, "a deleted member drops the chunk")

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("C1", false)
		return err
	})
	assert.Empty(t, f.search(wire.SearchQuery{Query: "teapot"}).Results, "a channel left since indexing is unjoined now")
	assert.Empty(t, f.search(wire.SearchQuery{Query: "teapot", IncludeUnjoined: true}).Results,
		"its chunk sits in the joined table until the index moves it")
	f.drain()
	assert.Equal(t, []string{"C1"}, convIDs(f.search(wire.SearchQuery{Query: "teapot", IncludeUnjoined: true})))
}

func TestSearchLimitKeepsBestUnits(t *testing.T) {
	f := newFixture(t)
	for d := range 4 {
		f.add(post("C1", at(d, 10), "U1", long("token")))
	}
	f.add(post("P1", at(0, 10), "U1", long("token", "token", "token")), post("P1", at(1, 10), "U1", long("token")))
	f.drain()

	r := f.search(wire.SearchQuery{Query: "token"})
	assert.Len(t, resultTS(r), 6)
	assert.False(t, r.Truncated)
	assert.Zero(t, r.Dropped)
	assert.Equal(t, []string{}, r.RetrievalCapped)

	r = f.search(wire.SearchQuery{Query: "token", Limit: 1})
	assert.Equal(t, []string{at(0, 10)}, resultTS(r))
	assert.Equal(t, []string{"P1"}, convIDs(r), "the best unit, from either conversation")
	assert.Equal(t, 5, r.Dropped, "the units past --limit")
	assert.True(t, r.Truncated)

	r = f.search(wire.SearchQuery{Query: "token", Limit: 3})
	assert.Len(t, resultTS(r), 3)
	assert.Equal(t, "P1", convIDs(r)[0], "conversations ordered by their best kept unit")
	assert.Equal(t, 3, r.Dropped)
}

func TestSearchLimitStillCuts(t *testing.T) {
	f := newFixture(t)
	for d := range 6 {
		f.add(post("C1", at(d, 10), "U1", long("token")))
	}
	f.add(post("C1", at(6, 10), "U1", long("token", "zebra", "zebra")))
	f.drain()

	r := f.search(wire.SearchQuery{Query: "token zebra"})
	assert.Equal(t, []string{at(6, 10)}, resultTS(r), "the common word alone scores under the floor")
	assert.Equal(t, 6, r.Dropped)
	limited := f.search(wire.SearchQuery{Query: "token zebra", Limit: 5})
	assert.Equal(t, resultTS(r), resultTS(limited), "--limit does not lift the cut")
	assert.Equal(t, 6, limited.Dropped)
}

func TestSearchLimitMovesParentPrelude(t *testing.T) {
	f := newFixture(t)
	msgs := []store.Message{post("C1", at(0, 0), "U1", long("opener"))}
	for i := 1; i <= 25; i++ {
		text := long("reply")
		switch i {
		case 1:
			text = long("needle")
		case 22:
			text = long("needle", "needle", "needle")
		}
		msgs = append(msgs, reply("C1", at(0, 0), at(0, i), "U2", text))
	}
	f.add(msgs...)
	f.drain()

	units := f.search(wire.SearchQuery{Query: "needle"}).Results[0].Weeks[0].Days[0].Units
	require.Len(t, units, 2)
	assert.Equal(t, 1, units[0].Position.From, "the first unit holds the parent")
	assert.Nil(t, units[0].Parent)
	assert.Nil(t, units[1].Parent)

	_, _, u := only(t, f.search(wire.SearchQuery{Query: "needle", Limit: 1}))
	assert.Contains(t, tsOf(u.Messages), at(0, 22), "the stronger passage is kept")
	require.NotNil(t, u.Parent, "the unit holding the parent was cut: the kept one carries it")
	assert.Equal(t, at(0, 0), u.Parent.TS)
}

func TestSearchNoMatchCoverage(t *testing.T) {
	f := newFixture(t)
	// scopes names each block: its conversation, or its count when summarized.
	scopes := func(r wire.SearchResult) []string {
		out := []string{}
		for _, b := range r.Freshness {
			assert.Equal(t, wire.ScopeConversation, b.Scope)
			out = append(out, cmp.Or(b.Conversation, fmt.Sprint(b.Count)))
		}
		return out
	}
	r := f.search(wire.SearchQuery{Query: "absent"})
	assert.Equal(t, wire.SearchNoMatch, r.Status)
	assert.Equal(t, []wire.SearchConversation{}, r.Results)
	assert.Equal(t, []string{"4"}, scopes(r), "the whole scope in one block")

	assert.Equal(t, []string{"5"}, scopes(f.search(wire.SearchQuery{Query: "absent", IncludeUnjoined: true})))
	assert.Equal(t, []string{"D1"}, scopes(f.search(wire.SearchQuery{Query: "absent", Kinds: []string{"dm"}})), "one: as is")
	assert.Equal(t, []string{"P1"}, scopes(f.search(wire.SearchQuery{Query: "absent", Channels: []string{"secret"}})))
	assert.Equal(t, []string{}, scopes(f.search(wire.SearchQuery{Query: "absent", Channels: []string{"general"}, DMs: []string{"bob"}})))

	f.add(post("C1", at(0, 10), "U1", long("lantern")))
	f.drain()
	r = f.search(wire.SearchQuery{Query: "lantern", Channels: []string{"general", "secret", "random"}, IncludeUnjoined: true})
	assert.Equal(t, []string{"C1", "2"}, scopes(r), "result blocks whole, the named rest summarized")
}

func TestSearchFooters(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("lantern")), post("P1", at(0, 10), "U1", long("lantern")))
	f.drain()

	f.exec("UPDATE coverage SET state = 'hydrating' WHERE conversation_id = 'C1'")
	f.exec("INSERT INTO gaps (team_id, scope, reason, from_ts, opened_at) VALUES (?, 'P1', 'disconnect', ?, 1)", team, at(0, 1))
	r := f.search(wire.SearchQuery{Query: "lantern"})
	assert.Equal(t, wire.SearchDegraded, r.Status)
	assert.Equal(t, []wire.SearchFooter{{Kind: wire.FooterHydrating, Count: 1, Conversations: []string{"C1"}}}, r.Footers,
		"recovery gaps do not contribute to search footers")

	f.exec("UPDATE gaps SET closed_at = 2 WHERE scope = 'P1'")
	f.exec("UPDATE coverage SET state = 'current' WHERE conversation_id = 'C1'")
	r = f.search(wire.SearchQuery{Query: "lantern"})
	assert.Equal(t, wire.SearchOK, r.Status, "a past outage is not a reason")
	assert.Empty(t, r.Footers)

	f.sc.FeedLive = false
	r = f.search(wire.SearchQuery{Query: "lantern", Channels: []string{"secret"}})
	assert.Equal(t, wire.SearchFooter{Kind: wire.FooterHydrating, Count: 1, Conversations: []string{"P1"}}, r.Footers[0],
		"a joined conversation is stale without the live feed")
}

func TestSearchOmitsRecoveryGaps(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("lantern")))
	f.drain()
	f.exec("UPDATE coverage SET state = 'gap' WHERE conversation_id = 'C1'")
	f.exec("INSERT INTO gaps (team_id, scope, reason, from_ts, opened_at) VALUES (?, 'C1', 'disconnect', ?, 1)", team, at(0, 1))

	for _, query := range []string{"lantern", "absent"} {
		for _, channels := range [][]string{{"C1"}, {"P1", "C1"}} {
			r := f.search(wire.SearchQuery{Query: query, Channels: channels})
			wantStatus := wire.SearchOK
			if query == "absent" {
				wantStatus = wire.SearchNoMatch
			}
			assert.Equal(t, wantStatus, r.Status)
			assert.Empty(t, r.Footers)
			assert.Empty(t, r.Freshness[0].State, "neither a gap nor a false current claim")
			b, err := json.Marshal(r)
			require.NoError(t, err)
			assert.NotContains(t, string(b), `:"gap"`)
			assert.NotContains(t, string(b), "gap_pending")
			var doc struct{ Freshness []map[string]any }
			require.NoError(t, json.Unmarshal(b, &doc))
			assert.NotContains(t, doc.Freshness[0], "state")
		}
	}

	c, err := f.st.Conversation(t.Context(), team, "C1")
	require.NoError(t, err)
	ordinary, err := f.s.Reads.ConversationFreshness(t.Context(), f.sc, c)
	require.NoError(t, err)
	assert.Equal(t, wire.FreshGap, ordinary.State, "other reads retain recovery state")
	assert.True(t, ordinary.GapPending, "search did not close the gap")

	f.exec("UPDATE coverage SET state = 'current' WHERE conversation_id = 'C1'")
	r := f.search(wire.SearchQuery{Query: "lantern", Channels: []string{"C1"}})
	assert.Empty(t, r.Freshness[0].State, "an open gap also suppresses a current row's claim")
	assert.Equal(t, wire.SearchOK, r.Status)

	f.exec("UPDATE coverage SET state = 'gap' WHERE conversation_id = 'C1'")
	f.sc.FeedLive = false
	r = f.search(wire.SearchQuery{Query: "lantern", Channels: []string{"C1"}})
	assert.Equal(t, wire.FreshStale, r.Freshness[0].State, "feed downtime is independent of recovery")
	assert.Equal(t, wire.SearchDegraded, r.Status)

	f.sc.FeedLive = true
	f.add(post("C1", at(1, 10), "U1", long("queued")))
	r = f.search(wire.SearchQuery{Query: "lantern", Channels: []string{"C1"}})
	assert.Equal(t, wire.SearchDegraded, r.Status, "index lag still reports during recovery")
	require.Len(t, r.Footers, 1)
	assert.Equal(t, []string{"C1"}, r.Footers[0].Conversations)
}

func TestSearchFootersCoverTheWholeScope(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("lantern")))
	f.drain()
	f.exec("UPDATE coverage SET state = 'hydrating' WHERE conversation_id = 'D1'")
	f.exec("UPDATE coverage SET state = 'gap' WHERE conversation_id = 'G1'")

	r := f.search(wire.SearchQuery{Query: "lantern"})
	assert.Equal(t, wire.SearchDegraded, r.Status, "D1 has no hit but is hydrating")
	assert.Equal(t, []wire.SearchFooter{{Kind: wire.FooterHydrating, Count: 1, Conversations: []string{"D1"}}}, r.Footers)
	require.Len(t, r.Freshness, 1, "freshness stays on the result conversations")
	assert.Equal(t, "C1", r.Freshness[0].Conversation)

	r = f.search(wire.SearchQuery{Query: "lantern", Kinds: []string{"channel"}})
	assert.Equal(t, wire.SearchOK, r.Status, "D1 and G1 are outside --kind channel")
	assert.Empty(t, r.Footers)
}

// TestSearchManyCandidatesStayUnderParameterLimit binds more ids than
// SQLite's 32766 query parameters; validation and message loading batch them.
// Hits span more conversations than one batch holds.
func TestSearchManyCandidatesStayUnderParameterLimit(t *testing.T) {
	f := newFixture(t)
	const convs = inBatch + 100
	f.write(func(tx *store.TeamTx) error {
		for i := range convs {
			c := store.Conversation{ID: fmt.Sprintf("CX%04d", i), Kind: store.KindChannel, Name: fmt.Sprintf("x%d", i), Joined: true}
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		return nil
	})
	msgs := []store.Message{post("C1", at(0, 10), "U1", long("lantern"))}
	for i := range convs {
		msgs = append(msgs, post(fmt.Sprintf("CX%04d", i), at(0, 10), "U1", long("lantern")))
	}
	f.add(msgs...)
	f.drain()
	const n = 33000
	p, err := f.s.plan(t.Context(), f.sc, wire.SearchQuery{Query: "lantern"})
	require.NoError(t, err)
	hits := make([]Hit, n)
	for i := range hits {
		hits[i] = Hit{ChunkID: int64(i + 1)}
	}
	kept, err := f.s.validate(t.Context(), f.st.Reader(), team, p, []store.Tier{store.TierJoined}, hits,
		map[int64]chunk{}, map[string]store.Conversation{})
	require.NoError(t, err)
	assert.Len(t, kept, convs+1)

	ts := make([]string, n)
	for i := range ts {
		ts[i] = fmt.Sprintf("1.%06d", i)
	}
	ts[n-1] = at(0, 10)
	got, err := f.st.MessagesAt(t.Context(), team, "C1", ts)
	require.NoError(t, err)
	require.Len(t, got, 1)
}

func TestHydratingFooterListsAtMostTenConversations(t *testing.T) {
	f := newFixture(t)
	f.add(post("C1", at(0, 10), "U1", long("lantern")))
	f.drain()
	f.write(func(tx *store.TeamTx) error {
		for i := range 12 {
			c := store.Conversation{ID: fmt.Sprintf("C%02d", 10+i), Kind: store.KindChannel, Name: fmt.Sprintf("chan-%d", i), Joined: true}
			if err := tx.UpsertConversation(c); err != nil {
				return err
			}
		}
		return nil
	})
	f.exec("UPDATE coverage SET state = 'hydrating' WHERE conversation_id LIKE 'C1_'")

	r := f.search(wire.SearchQuery{Query: "lantern"})
	require.Len(t, r.Footers, 1)
	assert.Equal(t, wire.FooterHydrating, r.Footers[0].Kind)
	assert.Equal(t, 12, r.Footers[0].Count, "count is the whole set")
	assert.Len(t, r.Footers[0].Conversations, wire.FooterConversationsCap, "ids are capped")
}
