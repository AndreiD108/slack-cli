package live

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/sync/live/slackws"
)

// captured is testdata/events in the order the smoke lane made them.
var captured = []string{
	"channel_created", "channel_joined", "member_joined_channel", "message.channel_join",
	"message~top", "message.message_replied", "message~reply", "reaction_added", "reaction_removed",
	"message.message_changed~edit", "message.message_deleted", "message.message_changed~thread",
	"channel_rename", "message.channel_name", "channel_archive",
}

func TestCapturedEventsApplyInOrder(t *testing.T) {
	fixtures := fakeslack.EventFixtures()
	require.ElementsMatch(t, slices.Collect(maps.Keys(fixtures)), captured, "every fixture is replayed")
	h := newHarness(t)
	for _, name := range captured {
		var head struct {
			Type    string `json:"type"`
			Subtype string `json:"subtype"`
		}
		raw := fixtures[name]
		require.NoError(t, json.Unmarshal(raw, &head), name)
		kind, _, _ := strings.Cut(name, "~")
		require.Equal(t, kind, strings.TrimSuffix(head.Type+"."+head.Subtype, "."), "fixture %s is named for its type", name)
		require.NoError(t, h.feed.frame(t.Context(), slackws.Frame{Type: head.Type, Subtype: head.Subtype, Raw: raw}), name)
	}
	assert.Empty(t, h.feed.Status().Unhandled, "every captured kind has a handler")
	assert.Empty(t, h.gaps(), "no captured event referenced a message the store lacked")
	assert.Empty(t, h.unknown)

	const channel, parent, reply = "C0EVT010000", "1700000104.000500", "1700000106.000700"
	conv, err := h.store.Conversation(t.Context(), team, channel)
	require.NoError(t, err)
	assert.True(t, conv.Joined)
	assert.True(t, conv.Archived)
	assert.Equal(t, "events-new", conv.Name)

	p, err := h.store.Message(t.Context(), team, channel, parent)
	require.NoError(t, err)
	assert.Equal(t, "invented text 4", p.Text, "the edit")
	assert.Equal(t, 0, p.ReplyCount, "its only reply was deleted")
	r, err := h.store.Message(t.Context(), team, channel, reply)
	require.NoError(t, err)
	assert.True(t, r.Deleted)
	var reactions int
	require.NoError(t, h.store.Reader().QueryRowContext(t.Context(), `SELECT COUNT(*) FROM reactions WHERE team_id = ?`, team).Scan(&reactions))
	assert.Zero(t, reactions, "added, then removed")

	kinds := map[string]int{}
	for _, e := range h.published {
		kinds[e.Kind]++
	}
	for _, k := range []string{"message", "message_changed", "message_deleted", "reaction_added", "reaction_removed"} {
		assert.Positive(t, kinds[k], "published %s", k)
	}
}
