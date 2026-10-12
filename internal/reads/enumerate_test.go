package reads

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestEnumerationPagingAndFreshness(t *testing.T) {
	r, s := seeded(t)
	s.Login, s.UserID = "a", "U1"
	write(t, r.Store, func(tx *store.TeamTx) error {
		for _, m := range []store.Message{
			{Conversation: "C2", TS: ts(8), User: "B1", BotName: "Build bot", Text: "card"},
			{Conversation: "D1", TS: ts(9), User: "UUNKNOWN", ThreadTS: ts(1), Text: "late reply"},
			{Conversation: "D1", TS: ts(1), User: "U1", ThreadTS: ts(1), ReplyCount: 2, LatestReply: ts(10)},
		} {
			if _, err := tx.WriteMessage(m, nil, nil); err != nil {
				return err
			}
		}
		return nil
	})
	q := wire.MessagesQuery{Limit: 2}
	var keys []string
	for {
		p, err := r.ListMessages(t.Context(), s, q)
		require.NoError(t, err)
		for _, m := range p.Items {
			keys = append(keys, m.Conversation+"/"+m.TS)
		}
		if q.Cursor == "" {
			assert.Equal(t, "D1/"+ts(9), keys[0])
			assert.Equal(t, "C2/"+ts(8), keys[1])
			assert.Contains(t, p.Freshness, wire.Freshness{Scope: wire.ScopeThread, Conversation: "D1", ThreadTS: ts(1), State: wire.FreshHydrating, RepliesPending: true})
			covered := 0
			for _, f := range p.Freshness {
				if f.Scope == wire.ScopeConversation {
					if f.Count > 0 {
						covered += f.Count
					} else {
						covered++
					}
				}
			}
			assert.Equal(t, 4, covered, "no-page conversations still covered")
		}
		if p.NextCursor == "" {
			break
		}
		q.Cursor = p.NextCursor
	}
	expected := []string{"D1/" + ts(9), "C2/" + ts(8)}
	for i := 8; i >= 1; i-- {
		if i == 1 {
			expected = append(expected, "D1/"+ts(1))
		}
		expected = append(expected, "C1/"+ts(i))
	}
	assert.Equal(t, expected, keys)
	for _, id := range []string{"B1", "UUNKNOWN"} {
		p, err := r.ListMessages(t.Context(), s, wire.MessagesQuery{Users: []string{id}, Limit: 50})
		require.NoError(t, err)
		require.Len(t, p.Items, 1)
		assert.Equal(t, id, p.Items[0].Author.ID)
	}
	p, err := r.ListMessages(t.Context(), s, wire.MessagesQuery{Since: ts(99), Limit: 50})
	require.NoError(t, err)
	assert.Empty(t, p.Items)
	assert.Equal(t, []wire.Freshness{{Scope: wire.ScopeConversation, Count: 4, State: wire.FreshHydrating}}, p.Freshness,
		"the hydrating conversations without a result share one block")
	write(t, r.Store, func(tx *store.TeamTx) error {
		now := time.Unix(1700000000, 0)
		for _, id := range []string{"C1", "D1", "G1"} {
			if err := coverage.FinishWindow(tx.Context(), tx.SQL(), team, id, ts(1), now); err != nil {
				return err
			}
			if err := coverage.Exhaust(tx.Context(), tx.SQL(), team, id, "", now); err != nil {
				return err
			}
		}
		return nil
	})
	p, err = r.ListMessages(t.Context(), s, wire.MessagesQuery{Since: ts(99), Limit: 50})
	require.NoError(t, err)
	assert.Equal(t, []wire.Freshness{{Scope: wire.ScopeConversation, Conversation: "C2", State: wire.FreshHydrating}}, p.Freshness,
		"one hydrating conversation keeps its own block")
}

func TestEnumerationCursorFencesAndNormalization(t *testing.T) {
	r, s := seeded(t)
	s.Login, s.UserID = "a", "U1"
	q := wire.MessagesQuery{Users: []string{"Robert", "U2"}, Types: []string{"dm", "channel", "channel"}, Limit: 2}
	first, err := r.ListMessages(t.Context(), s, q)
	require.NoError(t, err)
	require.NotEmpty(t, first.NextCursor)
	q.Cursor = first.NextCursor
	for _, change := range []func(*wire.MessagesQuery, *Scope){
		func(q *wire.MessagesQuery, _ *Scope) { q.Users = []string{"U1"} },
		func(q *wire.MessagesQuery, _ *Scope) { q.Types = []string{"dm"} },
		func(q *wire.MessagesQuery, _ *Scope) { yes := true; q.Joined = &yes },
		func(q *wire.MessagesQuery, _ *Scope) { q.Since = ts(1) },
		func(q *wire.MessagesQuery, _ *Scope) { q.Until = ts(8) },
		func(q *wire.MessagesQuery, _ *Scope) { q.Contains = "message" },
		func(_ *wire.MessagesQuery, s *Scope) { s.Login = "b" },
		func(_ *wire.MessagesQuery, s *Scope) { s.UserID = "U2" },
		func(_ *wire.MessagesQuery, s *Scope) { s.TeamID = "T2" },
	} {
		changed, scope := q, s
		change(&changed, &scope)
		_, err := r.ListMessages(t.Context(), scope, changed)
		require.Error(t, err)
		// A different team's name may fail resolution before the cursor check.
		assert.Contains(t, []failure.Class{failure.Usage, failure.NotFound}, failure.From(err).Class)
	}
	q.Users, q.Types, q.Full, q.Limit = []string{"U2"}, []string{"channel", "dm"}, true, 3
	next, err := r.ListMessages(t.Context(), s, q)
	require.NoError(t, err)
	assert.Equal(t, ts(6), next.Items[0].TS)
	cur, err := wire.DecodeCursor(q.Cursor, wire.CommandMessagesList, enumerationScope(s, q))
	require.NoError(t, err)
	for _, bad := range []wire.Cursor{
		{Command: wire.CommandMessagesHistory, Scope: cur.Scope, After: cur.After, ID: cur.ID, Dir: cur.Dir},
		{Command: cur.Command, Scope: cur.Scope, After: cur.After, ID: cur.ID, Dir: wire.CursorNewer},
		{Command: cur.Command, Scope: cur.Scope, After: cur.After, Dir: cur.Dir},
	} {
		q.Cursor = bad.Encode()
		_, err := r.ListMessages(t.Context(), s, q)
		require.Error(t, err)
		assert.Equal(t, failure.Usage, failure.From(err).Class)
	}
	_, err = r.ListMessages(t.Context(), s, wire.MessagesQuery{Users: []string{"bob"}, Limit: 50})
	require.Error(t, err)
	assert.Equal(t, failure.Usage, failure.From(err).Class)
}

func TestEnumerationRendering(t *testing.T) {
	r, s := seeded(t)
	write(t, r.Store, func(tx *store.TeamTx) error {
		_, err := tx.WriteMessage(store.Message{Conversation: "C1", TS: ts(9), User: "U2", Text: "hello <@U1> <https://example.test|link>"},
			[]store.Reaction{{Name: "wave", User: "U1"}}, []store.File{{ID: "F1", Name: "a.txt", Title: "A file", Permalink: "https://example.test/file"}})
		return err
	})
	q := wire.MessagesQuery{Since: ts(9), Limit: 50}
	compact, err := r.ListMessages(t.Context(), s, q)
	require.NoError(t, err)
	q.Full = true
	full, err := r.ListMessages(t.Context(), s, q)
	require.NoError(t, err)
	require.Len(t, compact.Items, 1)
	c, f := compact.Items[0], full.Items[0]
	assert.Empty(t, c.Reactions[0].Members)
	assert.Equal(t, []string{"U1"}, f.Reactions[0].Members)
	assert.Empty(t, c.Files[0].Title)
	assert.Equal(t, "A file", f.Files[0].Title)
	assert.Equal(t, "Ana", c.Mentions[0].Name)
	assert.Equal(t, "Bob", c.Author.Name)
	assert.Equal(t, "https://example.test", c.Links[0].URL)
	assert.NotEmpty(t, c.Permalink)
}

func TestEnumerationFreshnessAfterConcurrentScopeChange(t *testing.T) {
	for _, id := range []string{"CNEW", "C2"} {
		t.Run(id, func(t *testing.T) {
			r, s := seeded(t)
			yes := true
			cs, err := r.Store.Conversations(t.Context(), s.TeamID, store.ConversationFilter{Joined: &yes})
			require.NoError(t, err)
			// Commit between the production path's scope and message selections.
			write(t, r.Store, func(tx *store.TeamTx) error {
				if err := tx.UpsertConversation(store.Conversation{ID: id, Kind: store.KindChannel, Joined: true}); err != nil {
					return err
				}
				for _, m := range []store.Message{
					{Conversation: id, TS: ts(20), User: "U1", ThreadTS: ts(20), ReplyCount: 2, LatestReply: ts(22)},
					{Conversation: id, TS: ts(21), User: "U1", ThreadTS: ts(20), Text: "stored reply"},
				} {
					if _, err := tx.WriteMessage(m, nil, nil); err != nil {
						return err
					}
				}
				return nil
			})
			rows, err := r.Store.ListMessages(t.Context(), s.TeamID, store.MessageFilter{Joined: &yes, Since: ts(21), Until: ts(21), Limit: 50})
			require.NoError(t, err)
			out, err := r.enumerationRecords(t.Context(), s, cs, rows, false)
			require.NoError(t, err)
			require.Len(t, out.Items, 1)
			assert.Equal(t, id, out.Items[0].Conversation)
			assert.Contains(t, out.Freshness, wire.Freshness{Scope: wire.ScopeThread, Conversation: id, ThreadTS: ts(20), State: wire.FreshHydrating, RepliesPending: true})
			found := false
			for _, f := range out.Freshness {
				assert.NotEmpty(t, f.Scope)
				assert.NotEmpty(t, f.State)
				if f.Scope == wire.ScopeConversation && f.Conversation == id {
					found = true
					assert.Equal(t, wire.FreshHydrating, f.State)
				}
			}
			assert.True(t, found, "returned conversation needs its own valid coverage block")
		})
	}
}
