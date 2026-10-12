package personal

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestSavedRefreshWalksEveryFilterAndDropsVanishedItems(t *testing.T) {
	f := newFake(t)
	st := openStore(t)
	f.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true})
	for _, ts := range []string{"1.000001", "1.000002", "1.000003"} {
		f.ws.Post("C1", fakeslack.SimMessage{TS: ts, User: self, Text: "m"})
		_, err := f.client.SavedAdd(t.Context(), slackapi.SavedRef{Type: "message", ID: "C1", TS: ts}, 0)
		require.NoError(t, err)
	}
	_, err := f.client.SavedUpdate(t.Context(), slackapi.SavedRef{Type: "message", ID: "C1", TS: "1.000002"}, "completed", nil)
	require.NoError(t, err)
	_, err = f.client.SavedUpdate(t.Context(), slackapi.SavedRef{Type: "message", ID: "C1", TS: "1.000003"}, "archived", nil)
	require.NoError(t, err)
	_, err = f.client.AddReminder(t.Context(), "stretch", 2000000000)
	require.NoError(t, err)
	require.NoError(t, st.WriteTeam(t.Context(), scope, func(tx *store.TeamTx) error {
		return userstate.UpsertSaved(tx, userstate.SavedItem{ItemType: "message", ItemID: "C9", TS: "9.000000", State: "in_progress"})
	}))

	f.refresh(t, st, Saved)
	states := map[string]string{}
	for _, it := range saved(t, st) {
		states[it.ItemID+"/"+it.TS] = it.State
		if it.ItemType == userstate.SavedReminder {
			assert.Equal(t, "stretch", it.Text)
			assert.Equal(t, int64(2000000000), it.DateDue)
		}
	}
	assert.Equal(t, map[string]string{
		"C1/1.000001": "in_progress", "C1/1.000002": "completed", "C1/1.000003": "archived", "Sa0001/": "in_progress",
	}, states, "every filter is read; an item Slack no longer lists is removed")
	var filters []string
	for _, r := range f.srv.RequestsFor("saved.list") {
		filters = append(filters, r.Form.Get("filter"))
	}
	assert.Equal(t, slackapi.SavedFilters, filters)
}

func TestSavedRefreshRestartsWhenAnEventLandsMidway(t *testing.T) {
	f := newFake(t)
	st := openStore(t)
	f.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true})
	f.ws.Post("C1", fakeslack.SimMessage{TS: "1.000001", User: self, Text: "m"})
	ref := slackapi.SavedRef{Type: "message", ID: "C1", TS: "1.000001"}
	it, err := f.client.SavedAdd(t.Context(), ref, 0)
	require.NoError(t, err)

	r := NewRefresher(Saved, self)
	write := func(ctx context.Context, fn func(*store.TeamTx) error) error { return st.WriteTeam(ctx, scope, fn) }
	done, err := r.Step(t.Context(), f.client, write)
	require.NoError(t, err)
	require.False(t, done)
	require.NoError(t, f.client.SavedDelete(t.Context(), ref))
	applyAll(t, st, fmt.Sprintf(`{"type":"saved_deleted","saved":{"item_id":"C1","item_type":"message","ts":"1.000001","date_updated":%d}}`, it.DateUpdated))
	time.Sleep(2 * time.Millisecond)

	steps := 1
	for ; !done; steps++ {
		require.Less(t, steps, 20)
		done, err = r.Step(t.Context(), f.client, write)
		require.NoError(t, err)
	}
	assert.Equal(t, 2*len(slackapi.SavedFilters), steps, "the raced commit is refused and the walk starts over")
	assert.Empty(t, saved(t, st), "an item listed before its delete is not restored")
}

func TestMarkersRefreshReadsCountsAndSubscribedThreads(t *testing.T) {
	f := newFake(t)
	st := openStore(t)
	f.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true})
	f.ws.AddConversation(fakeslack.SimConversation{ID: "D1", Kind: "im", Peer: "U2"})
	f.ws.Post("C1", fakeslack.SimMessage{TS: "1.000001", User: self, Text: "m"})
	require.NoError(t, f.client.MarkConversation(t.Context(), "C1", "1.000001"))
	require.NoError(t, f.client.MarkThread(t.Context(), "C1", "1.000001", "1.000005", false))
	require.NoError(t, st.WriteTeam(t.Context(), scope, func(tx *store.TeamTx) error {
		return userstate.SetReadMarker(tx, "C7", "", "7.000000")
	}))

	assert.Equal(t, 2, f.refresh(t, st, Markers), "client.counts, then the thread view")
	assert.Equal(t, "1.000001", marker(t, st, "C1", ""))
	assert.Equal(t, "0000000000.000000", marker(t, st, "D1", ""))
	assert.Equal(t, "1.000004", marker(t, st, "C1", "1.000001"), "unread marks just before ts")
	assert.Empty(t, marker(t, st, "C7", ""), "a conversation Slack does not count loses its marker")
}

func TestSectionsRefreshReplacesTheSidebar(t *testing.T) {
	f := newFake(t)
	st := openStore(t)
	id, err := f.client.CreateSection(t.Context(), "work", "")
	require.NoError(t, err)
	require.NoError(t, f.client.SectionChannels(t.Context(), id, []string{"C1"}, nil))
	require.NoError(t, f.client.SetSection(t.Context(), id, "work", "", "Lchannels"))
	require.NoError(t, st.WriteTeam(t.Context(), scope, func(tx *store.TeamTx) error {
		return userstate.UpsertSection(tx, userstate.Section{ID: "Sgone", Type: "standard"})
	}))

	f.refresh(t, st, Sections)
	ids, channels := sectionIDs(t, st)
	assert.Equal(t, []string{"Lstars", id, "Lchannels", "Ldirect_messages"}, ids)
	assert.Equal(t, map[string][]string{id: {"C1"}}, channels)
}
