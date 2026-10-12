package reads

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestDraftReadFreshnessAndCursorIdentity(t *testing.T) {
	r, s := seeded(t)
	s.UserID = "UDRAFT"
	s.FeedLive = true
	s.LiveSince = time.Now().Add(-time.Hour)
	list := func() wire.DraftList {
		out, err := r.Drafts(t.Context(), s, wire.DraftsQuery{Limit: 1})
		require.NoError(t, err)
		return out
	}
	assert.Equal(t, wire.FreshStale, list().Freshness[0].State)
	write(t, r.Store, func(tx *store.TeamTx) error { return userstate.BeginDraftRefresh(tx, s.UserID, time.Now()) })
	assert.Equal(t, wire.FreshHydrating, list().Freshness[0].State)
	started := time.Now()
	rows := []userstate.Draft{}
	for _, id := range []string{"Df1", "Df2"} {
		d := slackapi.Draft{ID: id, TeamID: s.TeamID, UserID: s.UserID, Version: "1700000000.000001", Blocks: json.RawMessage(`[]`), Destinations: json.RawMessage(`[{"user_ids":["UPEER"]}]`)}
		if id == "Df2" {
			d.Scheduled = 1900000000
		}
		row, err := personal.DraftRow(d, nil, s.TeamID, s.UserID, started)
		require.NoError(t, err)
		rows = append(rows, row)
	}
	write(t, r.Store, func(tx *store.TeamTx) error { return userstate.ReplaceDrafts(tx, s.UserID, rows, started) })
	first := list()
	assert.Equal(t, wire.FreshCurrent, first.Freshness[0].State)
	require.Len(t, first.Items, 1)
	assert.Equal(t, "Df1", first.Items[0].ID)
	assert.Equal(t, []string{"UPEER"}, first.Items[0].Members)
	assert.Empty(t, first.Items[0].Conversation)
	require.NotEmpty(t, first.NextCursor)
	second, err := r.Drafts(t.Context(), s, wire.DraftsQuery{Limit: 1, Cursor: first.NextCursor})
	require.NoError(t, err)
	require.Len(t, second.Items, 1)
	assert.Equal(t, "Df2", second.Items[0].ID)
	assert.Equal(t, "scheduled", second.Items[0].State)
	for _, cursor := range []string{
		wire.Cursor{Command: "messages history", Scope: s.TeamID + "/" + s.UserID}.Encode(),
		wire.Cursor{Command: wire.CommandDraftsList, Scope: "TOTHER/" + s.UserID}.Encode(),
		wire.Cursor{Command: wire.CommandDraftsList, Scope: s.TeamID + "/UOTHER"}.Encode(),
	} {
		_, err := r.Drafts(t.Context(), s, wire.DraftsQuery{Cursor: cursor})
		require.Error(t, err)
	}
	s.FeedLive = false
	assert.Equal(t, wire.FreshStale, list().Freshness[0].State)
	s.FeedLive = true
	s.LiveSince = time.Now().Add(time.Second)
	assert.Equal(t, wire.FreshStale, list().Freshness[0].State, "a pre-reconnect listing cannot be current")
	s.LiveSince = started.Add(-time.Second)
	write(t, r.Store, func(tx *store.TeamTx) error { return userstate.StaleDrafts(tx, s.UserID) })
	assert.Equal(t, wire.FreshStale, list().Freshness[0].State)
}
