package personal

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	team = "T0SIM"
	self = "U0SELF"
	xoxc = "xoxc-sim"
	xoxd = "xoxd-sim"
)

var scope = store.Scope{TeamID: team, Generation: 1}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "sim.slack.com", Login: "sim", UserID: self, Generation: 1}))
	return st
}

func applyAll(t *testing.T, st *store.Store, events ...string) []apply.Result {
	t.Helper()
	reg := apply.NewRegistry()
	Register(reg)
	a := apply.New(st, nil, reg)
	var out []apply.Result
	for _, raw := range events {
		var head struct {
			Type string `json:"type"`
		}
		require.NoError(t, json.Unmarshal([]byte(raw), &head))
		res, err := a.Apply(t.Context(), apply.Target{TeamID: team, UserID: self, Scope: scope}, apply.Event{Kind: head.Type, Raw: json.RawMessage(raw)})
		require.NoError(t, err, head.Type)
		out = append(out, res)
	}
	return out
}

func saved(t *testing.T, st *store.Store) []userstate.SavedItem {
	t.Helper()
	items, err := userstate.SavedItems(st, t.Context(), team, userstate.SavedFilter{})
	require.NoError(t, err)
	return items
}

func marker(t *testing.T, st *store.Store, conv, thread string) string {
	t.Helper()
	m, _, err := userstate.GetReadMarker(st, t.Context(), team, conv, thread)
	require.NoError(t, err)
	return m.LastRead
}

func sectionIDs(t *testing.T, st *store.Store) ([]string, map[string][]string) {
	t.Helper()
	secs, err := userstate.Sections(st, t.Context(), team)
	require.NoError(t, err)
	var ids []string
	channels := map[string][]string{}
	for _, s := range secs {
		ids = append(ids, s.ID)
		if len(s.Channels) > 0 {
			channels[s.ID] = s.Channels
		}
	}
	return ids, channels
}

func TestEveryEventKindHasAResource(t *testing.T) {
	reg := apply.NewRegistry()
	Register(reg)
	for kind, res := range resourceOf {
		assert.True(t, reg.Handles(kind), kind)
		assert.Contains(t, Resources, res)
	}
	assert.Empty(t, ResourceOf("message"))
}

func TestSavedEventsAddUpdateAndDelete(t *testing.T) {
	st := openStore(t)
	applyAll(t, st,
		`{"type":"saved_added","saved":{"item_id":"C1","item_type":"message","ts":"1.000001","state":"in_progress","date_created":10,"date_updated":10}}`,
		`{"type":"saved_added","saved":{"item_id":"Sa1","item_type":"reminder","ts":"","state":"in_progress","date_due":99,"date_updated":11,
			"description":[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"call "},{"type":"user","user_id":"U2"}]}]}]}}`,
		`{"type":"saved_updated","saved":{"item_id":"C1","item_type":"message","ts":"1.000001","state":"completed","date_completed":20,"date_updated":20}}`,
		`{"type":"saved_updated","saved":{"item_id":"C1","item_type":"message","ts":"1.000001","state":"in_progress","date_updated":15}}`,
	)
	items := saved(t, st)
	require.Len(t, items, 2)
	byID := map[string]userstate.SavedItem{}
	for _, it := range items {
		byID[it.ItemID] = it
	}
	assert.Equal(t, "completed", byID["C1"].State, "a late, older update is ignored")
	assert.Equal(t, "call <@U2>", byID["Sa1"].Text)
	assert.Equal(t, int64(99), byID["Sa1"].DateDue)

	applyAll(t, st, `{"type":"saved_deleted","saved":{"item_id":"C1","item_type":"message","ts":"1.000001","date_updated":20}}`)
	items = saved(t, st)
	require.Len(t, items, 1)
	assert.Equal(t, "Sa1", items[0].ItemID)
}

func TestMarkEventsMoveConversationAndThreadMarkers(t *testing.T) {
	st := openStore(t)
	applyAll(t, st,
		`{"type":"channel_marked","channel":"C1","ts":"5.000000"}`,
		`{"type":"im_marked","channel":"D1","ts":"6.000000"}`,
		`{"type":"channel_marked","channel":"C1","ts":"4.999999"}`,
		`{"type":"thread_marked","subscription":{"channel":"C1","thread_ts":"3.000000","last_read":"3.000009","active":true}}`,
	)
	assert.Equal(t, "4.999999", marker(t, st, "C1", ""), "marked unread moves the marker back")
	assert.Equal(t, "6.000000", marker(t, st, "D1", ""))
	assert.Equal(t, "3.000009", marker(t, st, "C1", "3.000000"))
}

func TestSectionEventsRelinkAndMoveChannels(t *testing.T) {
	st := openStore(t)
	require.NoError(t, st.WriteTeam(t.Context(), scope, func(tx *store.TeamTx) error {
		return userstate.ReplaceSections(tx, []userstate.Section{
			{ID: "Lstars", Type: "stars", NextID: "Lchannels"},
			{ID: "Lchannels", Type: "channels", Channels: []string{"C1"}},
		}, time.Now())
	}))
	res := applyAll(t, st,
		`{"type":"channel_section_upserted","channel_section_id":"S1","channel_section_type":"standard","name":"work","emoji":"","next_channel_section_id":"Lchannels","last_update":5}`,
		`{"type":"channel_sections_channels_upserted","channel_section_id":"S1","channel_ids":["C1","C2"],"last_update":6}`,
		`{"type":"channel_sections_channels_removed","channel_section_id":"S1","channel_ids":["C2"],"last_update":7}`,
		`{"type":"channel_sections_channels_upserted","channel_section_id":"S9","channel_ids":["C5"],"last_update":7}`,
	)
	assert.False(t, res[1].Refresh)
	assert.True(t, res[3].Refresh, "channels for a section the store lacks ask for a refresh")
	ids, channels := sectionIDs(t, st)
	assert.Equal(t, []string{"Lstars", "S1", "Lchannels"}, ids)
	assert.Equal(t, []string{"C1"}, channels["S1"])
	assert.NotContains(t, channels, "Lchannels", "a conversation leaves its old section")

	applyAll(t, st,
		`{"type":"channel_section_upserted","channel_section_id":"S1","channel_section_type":"standard","name":"work","emoji":"","next_channel_section_id":null,"last_update":8}`,
	)
	ids, _ = sectionIDs(t, st)
	assert.Equal(t, []string{"Lstars", "Lchannels", "S1"}, ids, "next null moves the section last")

	applyAll(t, st, `{"type":"channel_section_deleted","channel_section_id":"S1"}`)
	ids, channels = sectionIDs(t, st)
	assert.Equal(t, []string{"Lstars", "Lchannels"}, ids)
	assert.NotContains(t, channels, "S1")
}

func TestSectionMapsTruncationFromThePageCursor(t *testing.T) {
	var s slackapi.ChannelSection
	require.NoError(t, json.Unmarshal([]byte(`{"channel_section_id":"S1","name":"n","type":"standard","emoji":"x",
		"next_channel_section_id":null,"last_updated":3,"channel_ids_page":{"channel_ids":["C1"],"count":7,"cursor":"abc"}}`), &s))
	got := Section(&s)
	assert.Equal(t, userstate.Section{ID: "S1", Name: "n", Type: "standard", Emoji: "x", Truncated: true, LastUpdated: 3, Channels: []string{"C1"}}, got)
}

func TestRichTextFlattensBlocksAndElements(t *testing.T) {
	assert.Equal(t, "see docs :wave: <#C1>", richText(json.RawMessage(`{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[
		{"type":"text","text":"see "},{"type":"link","url":"https://x.test","text":"docs"},{"type":"text","text":" "},
		{"type":"emoji","name":"wave"},{"type":"text","text":" "},{"type":"channel","channel_id":"C1"}]}]}`)))
	assert.Equal(t, "https://x.test", richText(json.RawMessage(`[{"type":"link","url":"https://x.test"}]`)))
	assert.Empty(t, richText(nil))
	assert.Empty(t, richText(json.RawMessage(`not json`)))
}

// fake is a fakeslack workspace serving the personal methods and a client for it.
type fake struct {
	ws     *fakeslack.Workspace
	srv    *fakeslack.Server
	client *slackapi.Client
}

type creds struct{}

func (creds) Session(context.Context) (slackapi.Session, error) {
	return slackapi.Session{Workspace: "sim.slack.com", XOXC: xoxc, XOXD: xoxd, Generation: 1}, nil
}

func newFake(t *testing.T) *fake {
	t.Helper()
	ws := fakeslack.NewWorkspace(team, self)
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServePersonal(ws)
	return &fake{ws: ws, srv: srv, client: slackapi.New(slackapi.Options{Credentials: creds{}, BaseURL: srv.URL, Interval: 1})}
}

// refresh runs resource's refresher to its end against st.
func (f *fake) refresh(t *testing.T, st *store.Store, resource string) int {
	t.Helper()
	time.Sleep(2 * time.Millisecond) // a seed in the refresh's first millisecond counts as a race
	r := NewRefresher(resource, self)
	write := func(ctx context.Context, fn func(*store.TeamTx) error) error { return st.WriteTeam(ctx, scope, fn) }
	for steps := 1; ; steps++ {
		done, err := r.Step(t.Context(), f.client, write)
		require.NoError(t, err)
		if done {
			return steps
		}
		require.Less(t, steps, 50)
	}
}
