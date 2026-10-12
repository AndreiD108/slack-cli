package reads

import (
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestSavedListMapsStatesTimesAndPages(t *testing.T) {
	r, s := seeded(t)
	write(t, r.Store, func(tx *store.TeamTx) error {
		return userstate.ReplaceSaved(tx, []userstate.SavedItem{
			{ItemType: userstate.SavedMessage, ItemID: "C1", TS: "1700000001.000100", State: "in_progress", DateCreated: 1700000300},
			{ItemType: userstate.SavedReminder, ItemID: "Sa1", State: "completed", Text: "call", DateCreated: 1700000200, DateDue: 1700000900, DateCompleted: 1700000950},
			{ItemType: userstate.SavedMessage, ItemID: "C2", TS: "1700000002.000100", State: "archived", DateCreated: 1700000100},
		}, time.Now())
	})
	ctx := t.Context()
	first, err := r.Saved(ctx, s, wire.SavedQuery{Limit: 2})
	require.NoError(t, err)
	require.Len(t, first.Items, 2)
	assert.Equal(t, wire.SavedItem{
		Type: "message", Conversation: "C1", TS: "1700000001.000100", State: wire.SavedOpen,
		Permalink: "https://acme.slack.com/archives/C1/p1700000001000100",
		CreatedAt: "2023-11-14T22:18:20Z",
	}, first.Items[0])
	assert.Equal(t, wire.SavedItem{
		Type: "reminder", ID: "Sa1", State: wire.SavedCompleted, Text: "call",
		CreatedAt: "2023-11-14T22:16:40Z", DueAt: "2023-11-14T22:28:20Z", DoneAt: "2023-11-14T22:29:10Z",
	}, first.Items[1])
	require.NotEmpty(t, first.NextCursor)
	assert.Equal(t, []wire.Freshness{{Scope: wire.ScopeSaved, State: wire.FreshHydrating}}, first.Freshness)

	rest, err := r.Saved(ctx, s, wire.SavedQuery{Limit: 2, Cursor: first.NextCursor})
	require.NoError(t, err)
	require.Len(t, rest.Items, 1)
	assert.Equal(t, wire.SavedArchived, rest.Items[0].State)
	assert.Empty(t, rest.NextCursor)

	_, err = r.Reminders(ctx, s, wire.SavedQuery{Limit: 2, Cursor: first.NextCursor})
	require.Error(t, err, "a saved list cursor is refused by reminders list")

	open, err := r.Saved(ctx, s, wire.SavedQuery{States: []string{wire.SavedOpen}, Conversation: "general", Limit: 10})
	require.NoError(t, err)
	require.Len(t, open.Items, 1)
	assert.Equal(t, "C1", open.Items[0].Conversation)

	reminders, err := r.Reminders(ctx, s, wire.SavedQuery{Limit: 10})
	require.NoError(t, err)
	require.Len(t, reminders.Items, 1)
	assert.Equal(t, "Sa1", reminders.Items[0].ID)
}

func TestOrganizationFreshnessFollowsEachResourceRefresh(t *testing.T) {
	r, s := seeded(t)
	live := time.Unix(1700000000, 0)
	s.Refreshed = map[string]time.Time{wire.ScopeSections: live.Add(time.Minute)}
	write(t, r.Store, func(tx *store.TeamTx) error {
		return userstate.ReplaceSections(tx, []userstate.Section{{ID: "S1", Type: "standard", Name: "work", Channels: []string{"C1"}}, {ID: "Lstars", Type: "stars"}}, time.Now())
	})
	secs, err := r.Sections(t.Context(), s)
	require.NoError(t, err)
	assert.Nil(t, secs.Freshness, "refreshed once")
	require.Len(t, secs.Items, 2)
	assert.Equal(t, []string{}, secs.Items[0].Conversations, "an empty section lists no conversations, not null")

	saved, err := r.Saved(t.Context(), s, wire.SavedQuery{Limit: 1})
	require.NoError(t, err)
	assert.Equal(t, []wire.Freshness{{Scope: wire.ScopeSaved, State: wire.FreshHydrating}}, saved.Freshness, "never refreshed")

	got, err := r.Conversation(t.Context(), s, "C1")
	require.NoError(t, err)
	assert.Equal(t, []wire.Freshness{
		{Scope: wire.ScopeConversation, Conversation: "C1", State: wire.FreshHydrating},
		{Scope: wire.ScopeReadMarkers, State: wire.FreshHydrating},
	}, got.Freshness, "the listed directory adds nothing; never refreshed read markers do")
}

func TestLastReadOnConversationAndThread(t *testing.T) {
	r, s := threaded(t)
	write(t, r.Store, func(tx *store.TeamTx) error {
		if err := userstate.SetReadMarker(tx, "C1", "", ts(5)); err != nil {
			return err
		}
		return userstate.SetReadMarker(tx, "C1", ts(8), ts(9))
	})
	got, err := r.Conversation(t.Context(), s, "C1")
	require.NoError(t, err)
	assert.Equal(t, ts(5), got.LastRead)
	replies, err := r.Replies(t.Context(), s, wire.RepliesQuery{Conversation: "C1", ThreadTS: ts(8), Limit: 10})
	require.NoError(t, err)
	assert.Equal(t, ts(9), replies.LastRead)
}
