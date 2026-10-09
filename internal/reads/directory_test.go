package reads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func ids[T any](items []T, id func(T) string) []string {
	out := make([]string, len(items))
	for i, x := range items {
		out[i] = id(x)
	}
	return out
}

func convID(c wire.Conversation) string { return c.ID }

func TestConversationsListFiltersAndPages(t *testing.T) {
	r, s := seeded(t)
	ctx := t.Context()
	all, err := r.Conversations(ctx, s, wire.ConversationsQuery{Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, []string{"D1", "C1", "G1", "C2"}, ids(all.Items, convID), "sorted by name; DMs (no name) first")
	assert.Empty(t, all.NextCursor)
	assert.Equal(t, []wire.Freshness{{Scope: wire.ScopeConversations, State: wire.FreshCurrent, ListedAt: "2023-11-14T22:13:20Z"}}, all.Freshness)

	dm := all.Items[0]
	assert.Empty(t, dm.Name)
	assert.Equal(t, []wire.MemberRef{{ID: "U2", Name: "Bob"}, {ID: "U1", Name: "Ana"}}, dm.Members, "peer first, then stored members")
	assert.Equal(t, []wire.MemberRef{{ID: "U1", Name: "Ana"}, {ID: "U2", Name: "Bob"}}, all.Items[2].Members, "group DM members from its name")
	general := all.Items[1]
	assert.Equal(t, "2023-11-14T22:13:20Z", general.Created)
	require.NotNil(t, general.MemberCount)
	assert.Equal(t, 3, *general.MemberCount)
	assert.True(t, all.Items[3].Archived, "archived conversations are annotated, not hidden")

	yes, no := true, false
	for name, tc := range map[string]struct {
		q    wire.ConversationsQuery
		want []string
	}{
		"kind":          {wire.ConversationsQuery{Kinds: []string{wire.KindDM, wire.KindGroupDM}}, []string{"D1", "G1"}},
		"unjoined":      {wire.ConversationsQuery{Joined: &no}, []string{"C2"}},
		"joined":        {wire.ConversationsQuery{Joined: &yes}, []string{"D1", "C1", "G1"}},
		"archived":      {wire.ConversationsQuery{Archived: &yes}, []string{"C2"}},
		"active":        {wire.ConversationsQuery{Archived: &no, Kinds: []string{wire.KindChannel}}, []string{"C1"}},
		"name contains": {wire.ConversationsQuery{NameContains: "GEN"}, []string{"C1"}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.q.Limit = 10
			got, err := r.Conversations(ctx, s, tc.q)
			require.NoError(t, err)
			assert.Equal(t, tc.want, ids(got.Items, convID))
		})
	}

	var paged []string
	q := wire.ConversationsQuery{Limit: 1}
	for range 5 {
		page, err := r.Conversations(ctx, s, q)
		require.NoError(t, err)
		paged = append(paged, ids(page.Items, convID)...)
		if page.NextCursor == "" {
			break
		}
		q.Cursor = page.NextCursor
	}
	assert.Equal(t, []string{"D1", "C1", "G1", "C2"}, paged, "one-item pages cover the list once, DM boundary included")

	_, err = r.Conversations(ctx, s, wire.ConversationsQuery{Limit: 1, Cursor: wire.Cursor{Command: wire.CommandMembersList, After: "x"}.Encode()})
	assert.Equal(t, failure.Usage, failure.From(err).Class, "a members cursor is refused")
}

func TestConversationGetAndResolve(t *testing.T) {
	r, s := seeded(t)
	ctx := t.Context()
	got, err := r.Conversation(ctx, s, "C1")
	require.NoError(t, err)
	assert.Equal(t, "general", got.Conversation.Name)
	require.Len(t, got.Freshness, 3)
	assert.Equal(t, wire.ScopeConversation, got.Freshness[1].Scope)
	assert.Equal(t, wire.ScopeReadMarkers, got.Freshness[2].Scope)
	assert.Empty(t, got.LastRead, "no marker stored yet")
	assert.Equal(t, wire.FreshHydrating, got.Freshness[1].State, "a joined conversation starts hydrating")
	assert.False(t, got.Conversation.Monitoring)
	assert.Empty(t, got.Conversation.MonitoringOverride, "absent under auto")

	write(t, r.Store, func(tx *store.TeamTx) error {
		_, err := tx.SetMonitoring("C1", store.MonitoringOn)
		return err
	})
	got, err = r.Conversation(ctx, s, "C1")
	require.NoError(t, err)
	assert.True(t, got.Conversation.Monitoring)
	assert.Equal(t, wire.MonitoringOn, got.Conversation.MonitoringOverride)

	write(t, r.Store, func(tx *store.TeamTx) error { return tx.SetMembers("G1", []string{"U1", "U3"}) })
	group, err := r.Conversation(ctx, s, "G1")
	require.NoError(t, err)
	assert.Equal(t, []wire.MemberRef{{ID: "U1", Name: "Ana"}, {ID: "U3", Name: "bob"}}, group.Conversation.Members,
		"stored members win over the handles in the name")

	_, err = r.Conversation(ctx, s, "general")
	f := failure.From(err)
	assert.Equal(t, failure.NotFound, f.Class)
	assert.Contains(t, f.NextStep, "slack-cli conversations resolve general")

	for query, want := range map[string][]string{
		"general": {"C1"}, "#general": {"C1"}, "GENERAL": {"C1"}, "C2": {"C2"}, "@bob": {"D1"}, "@Robert": {"D1"},
		"mpdm-ana--bob-1": {"G1"},
	} {
		m, err := r.ResolveConversation(ctx, s, query)
		require.NoError(t, err, query)
		assert.Equal(t, want, ids(m.Matches, func(x wire.ConversationMatch) string { return x.ID }), query)
	}
	m, err := r.ResolveConversation(ctx, s, "@bob")
	require.NoError(t, err)
	assert.Equal(t, "dm", m.Matches[0].MatchedOn)

	_, err = r.ResolveConversation(ctx, s, "#nope")
	f = failure.From(err)
	assert.Equal(t, failure.NotFound, f.Class)
	assert.Contains(t, f.NextStep, "conversations list --name-contains nope")
	_, err = r.ResolveConversation(ctx, s, "@gone")
	assert.Contains(t, failure.From(err).NextStep, "members resolve @gone", "a member without a DM")
}

func TestMembersListGetResolve(t *testing.T) {
	r, s := seeded(t)
	ctx := t.Context()
	all, err := r.Members(ctx, s, wire.MembersQuery{Limit: 10})
	require.NoError(t, err)
	memberID := func(m wire.Member) string { return m.ID }
	assert.Equal(t, []string{"U1", "U2", "U4", "U3"}, ids(all.Items, memberID), "sorted by handle")
	assert.Equal(t, wire.Member{
		ID: "U1", Handle: "ana", DisplayName: "Ana", RealName: "Ana Pop", Email: "ana@acme.test",
		Title: "Engineer", Timezone: "Europe/Bucharest",
	}, all.Items[0])
	assert.Equal(t, wire.ScopeMembers, all.Freshness[0].Scope)

	no := false
	active, err := r.Members(ctx, s, wire.MembersQuery{Deleted: &no, NameContains: "BOB", Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []string{"U2"}, ids(active.Items, memberID))
	next, err := r.Members(ctx, s, wire.MembersQuery{Deleted: &no, NameContains: "BOB", Limit: 1, Cursor: active.NextCursor})
	require.NoError(t, err)
	assert.Equal(t, []string{"U3"}, ids(next.Items, memberID), "display name bob matches too")
	assert.Empty(t, next.NextCursor)

	got, err := r.Member(ctx, s, "U4")
	require.NoError(t, err)
	assert.True(t, got.Member.Deleted)
	_, err = r.Member(ctx, s, "U9")
	assert.Contains(t, failure.From(err).NextStep, "members resolve U9")

	m, err := r.ResolveMember(ctx, s, "@Bob")
	require.NoError(t, err)
	require.Len(t, m.Matches, 2, "every exact match, never a pick")
	assert.Equal(t, []string{"handle", "display_name"}, m.Matches[0].MatchedOn)
	assert.Equal(t, []string{"display_name"}, m.Matches[1].MatchedOn)
	m, err = r.ResolveMember(ctx, s, "ANA@acme.test")
	require.NoError(t, err)
	assert.Equal(t, "U1", m.Matches[0].ID)
	assert.Equal(t, []string{"email"}, m.Matches[0].MatchedOn)
	_, err = r.ResolveMember(ctx, s, "bo")
	assert.Equal(t, failure.NotFound, failure.From(err).Class, "a prefix is not an exact match")
}
