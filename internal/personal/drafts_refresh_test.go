package personal

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func TestDraftRefreshKeepsRowsUntilComplete(t *testing.T) {
	f := newFake(t)
	st := openStore(t)
	f.srv.ServeDrafts(f.ws)
	old := f.ws.PutDraft(fakeslack.SimDraft{ID: "DfOld", Blocks: json.RawMessage(`[]`), Destinations: json.RawMessage(`[{"channel_id":"C1"}]`)})
	f.refresh(t, st, Drafts)
	status, err := userstate.GetDraftRefresh(st, t.Context(), team, self)
	require.NoError(t, err)
	assert.Equal(t, "current", status.State)
	started := status.ListedAt
	old.Deleted = true
	old.Version = ""
	f.ws.PutDraft(old)
	newer := f.ws.PutDraft(fakeslack.SimDraft{ID: "DfNew", Blocks: json.RawMessage(`[]`), Destinations: json.RawMessage(`[{"channel_id":"C1"}]`)})
	pages := 0
	f.srv.Handle("drafts.list", func(r fakeslack.Request) (int, []byte) {
		pages++
		if pages == 1 {
			raw, err := json.Marshal(map[string]any{"ok": true, "drafts": []fakeslack.SimDraft{newer}, "has_more": true})
			require.NoError(t, err)
			return 200, raw
		}
		assert.Equal(t, newer.Version, r.Form.Get("next_ts"))
		return 200, []byte(`{"ok":true,"drafts":[],"has_more":true}`)
	})
	write := func(ctx context.Context, fn func(*store.TeamTx) error) error { return st.WriteTeam(ctx, scope, fn) }
	refresh := NewRefresher(Drafts, self)
	done, err := refresh.Step(t.Context(), f.client, write)
	require.NoError(t, err)
	require.False(t, done)
	rows, err := userstate.Drafts(st, t.Context(), team, self, "", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "DfOld", rows[0].ID)
	_, err = refresh.Step(t.Context(), f.client, write)
	require.Error(t, err)
	status, err = userstate.GetDraftRefresh(st, t.Context(), team, self)
	require.NoError(t, err)
	assert.Equal(t, "stale", status.State)
	assert.Equal(t, started, status.ListedAt)
	row, err := userstate.GetDraft(st, t.Context(), team, self, "DfOld")
	require.NoError(t, err)
	assert.True(t, row.Present)
	f.srv.ServeDrafts(f.ws)
	f.refresh(t, st, Drafts)
	row, err = userstate.GetDraft(st, t.Context(), team, self, "DfOld")
	require.NoError(t, err)
	assert.False(t, row.Present)
	assert.Empty(t, row.Raw)
	rows, err = userstate.Drafts(st, t.Context(), team, self, "", "", 100)
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "DfNew", rows[0].ID)
}

func TestDraftRefreshRestartsAfterNativeEvent(t *testing.T) {
	f := newFake(t)
	st := openStore(t)
	d := f.ws.PutDraft(fakeslack.SimDraft{ID: "Df1", Blocks: json.RawMessage(`[]`), Destinations: json.RawMessage(`[{"channel_id":"C1"}]`)})
	raw, err := json.Marshal(map[string]any{"ok": true, "drafts": []fakeslack.SimDraft{d}, "has_more": true})
	require.NoError(t, err)
	f.srv.Reply("drafts.list", raw)
	write := func(ctx context.Context, fn func(*store.TeamTx) error) error { return st.WriteTeam(ctx, scope, fn) }
	refresh := NewRefresher(Drafts, self)
	done, err := refresh.Step(t.Context(), f.client, write)
	require.NoError(t, err)
	require.False(t, done)
	require.NoError(t, write(t.Context(), func(tx *store.TeamTx) error { return userstate.DraftsChanged(tx, self) }))
	f.srv.Reply("drafts.list", []byte(`{"ok":true,"drafts":[],"has_more":false}`))
	done, err = refresh.Step(t.Context(), f.client, write)
	require.NoError(t, err)
	assert.False(t, done, "a raced snapshot must not commit")
	f.refresh(t, st, Drafts)
	rows, err := userstate.Drafts(st, t.Context(), team, self, "", "", 100)
	require.NoError(t, err)
	assert.Empty(t, rows)
}

func TestDraftRowRejectsWrongIdentity(t *testing.T) {
	d := slackapi.Draft{ID: "Df1", Version: "1700000000.000001", TeamID: team, UserID: self, Blocks: json.RawMessage(`[]`), Destinations: json.RawMessage(`[{"channel_id":"C1"}]`)}
	for _, identity := range [][2]string{{"TOTHER", self}, {team, "UOTHER"}} {
		_, err := DraftRow(d, nil, identity[0], identity[1], time.Now())
		require.Error(t, err)
	}
}
