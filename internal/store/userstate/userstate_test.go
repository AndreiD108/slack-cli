package userstate

import (
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func savedItems(t *testing.T, s *store.Store, f SavedFilter) []SavedItem {
	t.Helper()
	items, err := SavedItems(s, t.Context(), "T1", f)
	require.NoError(t, err)
	return items
}

func TestSavedUpsertKeepsTheLaterUpdateAndReplaceDropsVanished(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceSaved(tx, []SavedItem{
			{ItemType: SavedMessage, ItemID: "C1", TS: "1.000001", State: "in_progress", DateCreated: 10, DateUpdated: 10},
			{ItemType: SavedReminder, ItemID: "Sa1", State: "in_progress", Text: "call", DateCreated: 20, DateDue: 99, DateUpdated: 20},
		}, later())
	})
	write(t, s, sc, func(tx *store.TeamTx) error {
		if err := UpsertSaved(tx, SavedItem{ItemType: SavedMessage, ItemID: "C1", TS: "1.000001", State: "completed", DateUpdated: 30}); err != nil {
			return err
		}
		return UpsertSaved(tx, SavedItem{ItemType: SavedMessage, ItemID: "C1", TS: "1.000001", State: "in_progress", DateUpdated: 15})
	})
	got := savedItems(t, s, SavedFilter{Key: &SavedKey{SavedMessage, "C1", "1.000001"}})
	require.Len(t, got, 1)
	assert.Equal(t, "completed", got[0].State, "an older update does not overwrite a newer one")

	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceSaved(tx, []SavedItem{{ItemType: SavedReminder, ItemID: "Sa1", State: "completed", DateCreated: 20, DateUpdated: 40}}, later())
	})
	got = savedItems(t, s, SavedFilter{})
	require.Len(t, got, 1, "a refresh removes items Slack no longer lists")
	assert.Equal(t, "Sa1", got[0].ItemID)

	write(t, s, sc, func(tx *store.TeamTx) error { return DeleteSaved(tx, SavedKey{SavedReminder, "Sa1", ""}, 40) })
	assert.Empty(t, savedItems(t, s, SavedFilter{}))
}

func TestSavedDeletionFencesLateEvents(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	key := SavedKey{SavedReminder, "Sa1", ""}
	item := func(state string, updated int64) SavedItem {
		return SavedItem{ItemType: SavedReminder, ItemID: "Sa1", State: state, DateUpdated: updated}
	}
	write(t, s, sc, func(tx *store.TeamTx) error { return UpsertSaved(tx, item("completed", 30)) })
	write(t, s, sc, func(tx *store.TeamTx) error { return DeleteSaved(tx, key, 30) })
	write(t, s, sc, func(tx *store.TeamTx) error { return UpsertSaved(tx, item("completed", 30)) })
	assert.Empty(t, savedItems(t, s, SavedFilter{}), "a late event of the deleted state does not restore it")

	write(t, s, sc, func(tx *store.TeamTx) error { return UpsertSaved(tx, item("in_progress", 31)) })
	require.Len(t, savedItems(t, s, SavedFilter{}), 1, "a newer add passes the fence")
	write(t, s, sc, func(tx *store.TeamTx) error { return DeleteSaved(tx, key, 30) })
	require.Len(t, savedItems(t, s, SavedFilter{}), 1, "a late delete keeps a newer item")

	write(t, s, sc, func(tx *store.TeamTx) error { return DeleteSaved(tx, key, 31) })
	write(t, s, sc, func(tx *store.TeamTx) error { return ReplaceSaved(tx, []SavedItem{item("in_progress", 31)}, later()) })
	require.Len(t, savedItems(t, s, SavedFilter{}), 1, "a refresh listing the item restores it")
	write(t, s, sc, func(tx *store.TeamTx) error { return UpsertSaved(tx, item("completed", 31)) })
	assert.Equal(t, "completed", savedItems(t, s, SavedFilter{})[0].State, "a listed item drops its fence")
}

func TestSavedItemsFiltersAndPagesNewestFirst(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceSaved(tx, []SavedItem{
			{ItemType: SavedMessage, ItemID: "C1", TS: "1.000001", State: "in_progress", DateCreated: 10},
			{ItemType: SavedMessage, ItemID: "C2", TS: "2.000001", State: "completed", DateCreated: 30},
			{ItemType: SavedMessage, ItemID: "C1", TS: "3.000001", State: "in_progress", DateCreated: 30, DateDue: 50},
			{ItemType: SavedReminder, ItemID: "Sa1", State: "in_progress", DateCreated: 20, DateDue: 60},
		}, later())
	})
	keys := func(items []SavedItem) []string {
		var out []string
		for _, it := range items {
			out = append(out, it.ItemID+"/"+it.TS)
		}
		return out
	}
	assert.Equal(t, []string{"C1/3.000001", "C2/2.000001", "Sa1/", "C1/1.000001"}, keys(savedItems(t, s, SavedFilter{})))
	assert.Equal(t, []string{"C1/3.000001", "C1/1.000001"}, keys(savedItems(t, s, SavedFilter{Conversation: "C1"})))
	assert.Equal(t, []string{"C2/2.000001"}, keys(savedItems(t, s, SavedFilter{States: []string{"completed"}})))
	assert.Equal(t, []string{"C1/3.000001", "Sa1/"}, keys(savedItems(t, s, SavedFilter{DueOnly: true})))
	assert.Equal(t, []string{"Sa1/"}, keys(savedItems(t, s, SavedFilter{Types: []string{SavedReminder}})))

	first := savedItems(t, s, SavedFilter{Limit: 2})
	assert.Equal(t, []string{"C1/3.000001", "C2/2.000001"}, keys(first))
	last := first[1]
	k := last.Key()
	assert.Equal(t, []string{"Sa1/", "C1/1.000001"}, keys(savedItems(t, s, SavedFilter{AfterCreated: last.DateCreated, After: &k})))
}

func TestReadMarkersReplaceWholeSetUnlessChangedSince(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceReadMarkers(tx, []ReadMarker{
			{Conversation: "C1", LastRead: "1.000001"},
			{Conversation: "C2", LastRead: "2.000001"},
			{Conversation: "C1", ThreadTS: "1.000001", LastRead: "1.000005"},
		}, later())
	})
	m, ok, err := GetReadMarker(s, t.Context(), "T1", "C1", "1.000001")
	require.NoError(t, err)
	require.True(t, ok)
	assert.Equal(t, "1.000005", m.LastRead)
	assert.False(t, m.UpdatedAt.IsZero())

	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceReadMarkers(tx, []ReadMarker{{Conversation: "C1", LastRead: "1.000009"}}, later())
	})
	assert.Equal(t, "1.000009", marker(t, s, "C1", ""))
	assert.Empty(t, marker(t, s, "C2", ""), "a conversation Slack no longer counts loses its marker")
	assert.Empty(t, marker(t, s, "C1", "1.000001"), "a thread off Slack's view has no confirmed marker")

	since := time.Now()
	write(t, s, sc, func(tx *store.TeamTx) error { return SetReadMarker(tx, "C1", "", "1.000002") })
	assert.Equal(t, "1.000002", marker(t, s, "C1", ""), "a marker moves back when marked unread")
	require.ErrorIs(t, s.WriteTeam(t.Context(), sc, func(tx *store.TeamTx) error {
		return ReplaceReadMarkers(tx, []ReadMarker{{Conversation: "C1", LastRead: "1.000009"}}, since)
	}), ErrRefreshRaced)
	assert.Equal(t, "1.000002", marker(t, s, "C1", ""), "a refresh that began before the event does not overwrite it")
}

func TestRefreshRacedByEventsIsRefused(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	since := time.Now()
	write(t, s, sc, func(tx *store.TeamTx) error { return DeleteSaved(tx, SavedKey{SavedReminder, "Sa1", ""}, 5) })
	require.ErrorIs(t, s.WriteTeam(t.Context(), sc, func(tx *store.TeamTx) error {
		return ReplaceSaved(tx, []SavedItem{{ItemType: SavedReminder, ItemID: "Sa1", State: "in_progress", DateUpdated: 5}}, since)
	}), ErrRefreshRaced, "an item listed before its delete is not restored")
	assert.Empty(t, savedItems(t, s, SavedFilter{}))

	write(t, s, sc, func(tx *store.TeamTx) error { return UpsertSection(tx, Section{ID: "S1", Type: "standard"}) })
	since = time.Now()
	write(t, s, sc, func(tx *store.TeamTx) error { return DeleteSection(tx, "S1") })
	require.ErrorIs(t, s.WriteTeam(t.Context(), sc, func(tx *store.TeamTx) error {
		return ReplaceSections(tx, []Section{{ID: "S1", Type: "standard"}}, since)
	}), ErrRefreshRaced)
	write(t, s, sc, func(tx *store.TeamTx) error {
		return UpsertSection(tx, Section{ID: "S1", Type: "standard", Name: "late", LastUpdated: 9})
	})
	order, _ := sidebar(t, s)
	assert.Empty(t, order, "a late event for a deleted section does not bring it back")
	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceSections(tx, []Section{{ID: "S2", Type: "standard"}}, later())
	})
	write(t, s, sc, func(tx *store.TeamTx) error {
		return UpsertSection(tx, Section{ID: "S1", Type: "standard", Name: "late", LastUpdated: 9})
	})
	order, _ = sidebar(t, s)
	assert.Equal(t, []string{"S2"}, order, "a refresh that does not list it keeps the tombstone")

	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceSections(tx, []Section{{ID: "S1", Type: "standard"}}, later())
	})
	order, _ = sidebar(t, s)
	assert.Equal(t, []string{"S1"}, order, "a refresh that began after the delete restores a listed section")
}

func later() time.Time { return time.Now().Add(time.Second) }

func marker(t *testing.T, s *store.Store, conv, thread string) string {
	t.Helper()
	m, _, err := GetReadMarker(s, t.Context(), "T1", conv, thread)
	require.NoError(t, err)
	return m.LastRead
}

func sidebar(t *testing.T, s *store.Store) ([]string, map[string][]string) {
	t.Helper()
	secs, err := Sections(s, t.Context(), "T1")
	require.NoError(t, err)
	var ids []string
	channels := map[string][]string{}
	for _, sec := range secs {
		ids = append(ids, sec.ID)
		if len(sec.Channels) > 0 {
			channels[sec.ID] = sec.Channels
		}
	}
	return ids, channels
}

func TestSectionsFollowSlackOrderAndMoves(t *testing.T) {
	s := openTest(t)
	sc := bind(t, s, "T1", 1)
	write(t, s, sc, func(tx *store.TeamTx) error {
		return ReplaceSections(tx, []Section{
			{ID: "S3", Type: "standard", Name: "c", Channels: []string{"C3"}, LastUpdated: 5},
			{ID: "S1", Type: "stars", NextID: "S2", Channels: []string{"C1"}, Truncated: true, LastUpdated: 5},
			{ID: "S2", Type: "standard", Name: "b", NextID: "S3", LastUpdated: 5},
		}, later())
	})
	ids, channels := sidebar(t, s)
	assert.Equal(t, []string{"S1", "S2", "S3"}, ids)
	assert.Equal(t, map[string][]string{"S1": {"C1"}, "S3": {"C3"}}, channels)

	write(t, s, sc, func(tx *store.TeamTx) error {
		// S3 moves before S2, as users.channelSections.set with next S2 does.
		return UpsertSection(tx, Section{ID: "S3", Type: "standard", Name: "c", NextID: "S2", LastUpdated: 6})
	})
	ids, _ = sidebar(t, s)
	assert.Equal(t, []string{"S1", "S3", "S2"}, ids)

	write(t, s, sc, func(tx *store.TeamTx) error {
		if err := UpsertSection(tx, Section{ID: "S4", Type: "standard", Name: "new", LastUpdated: 7}); err != nil {
			return err
		}
		// An older event does not undo the move.
		return UpsertSection(tx, Section{ID: "S3", Type: "standard", Name: "old", LastUpdated: 1})
	})
	ids, _ = sidebar(t, s)
	assert.Equal(t, []string{"S1", "S3", "S2", "S4"}, ids, "a new section goes last")
	secs, err := Sections(s, t.Context(), "T1")
	require.NoError(t, err)
	assert.Equal(t, "c", secs[1].Name)
	assert.True(t, secs[0].Truncated, "an upsert keeps the listing's truncated flag")

	write(t, s, sc, func(tx *store.TeamTx) error {
		if err := AddSectionChannels(tx, "S4", []string{"C3", "C9"}); err != nil {
			return err
		}
		if err := RemoveSectionChannels(tx, "S1", []string{"C1"}); err != nil {
			return err
		}
		return DeleteSection(tx, "S3")
	})
	ids, channels = sidebar(t, s)
	assert.Equal(t, []string{"S1", "S2", "S4"}, ids, "the section before a deleted one points past it")
	assert.Equal(t, map[string][]string{"S4": {"C3", "C9"}}, channels, "a conversation lives in one section")
	write(t, s, sc, func(tx *store.TeamTx) error {
		ok, err := HasSection(tx, "S3")
		assert.False(t, ok)
		return err
	})
}
