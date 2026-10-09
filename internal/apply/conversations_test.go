package apply

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func (f *fixture) conversation(id string) store.Conversation {
	f.t.Helper()
	c, err := f.store.Conversation(f.t.Context(), team, id)
	require.NoError(f.t, err)
	return c
}

func TestChannelLifecycleEvents(t *testing.T) {
	f := newFixture(t)
	f.apply("channel_created", map[string]any{"channel": map[string]any{"id": "C5", "name": "new", "created": 1700000000, "creator": "U9"}})
	c := f.conversation("C5")
	assert.Equal(t, store.KindChannel, c.Kind)
	assert.False(t, c.Joined, "created is not joined; the creator's join is its own event")

	f.apply("channel_joined", map[string]any{"channel": map[string]any{"id": "C5", "name": "new", "is_channel": true, "is_member": true}})
	assert.True(t, f.conversation("C5").Joined)
	assert.Equal(t, coverage.Hydrating, f.coverage("C5").State)

	f.apply("channel_archive", map[string]any{"channel": "C5", "user": "U9"})
	assert.True(t, f.conversation("C5").Archived)
	assert.True(t, f.conversation("C5").Joined, "archive keeps membership")
	f.apply("channel_unarchive", map[string]any{"channel": "C5", "user": "U9"})
	assert.False(t, f.conversation("C5").Archived)
	assert.Equal(t, []string{"channel_created", "channel_joined", "channel_archive", "channel_unarchive"}, kinds(f.seen))
}

func TestPrivateChannelEvents(t *testing.T) {
	f := newFixture(t)
	f.apply("group_joined", map[string]any{"channel": map[string]any{"id": "G1", "name": "secret", "is_group": true, "is_private": true}})
	g := f.conversation("G1")
	assert.Equal(t, store.KindPrivate, g.Kind)
	assert.True(t, g.Joined)

	f.apply("group_rename", map[string]any{"channel": map[string]any{"id": "G1", "name": "renamed"}})
	f.apply("group_archive", map[string]any{"channel": "G1"})
	g = f.conversation("G1")
	assert.Equal(t, "renamed", g.Name)
	assert.True(t, g.Archived)
	assert.True(t, g.Joined)
	f.apply("group_unarchive", map[string]any{"channel": "G1"})
	assert.False(t, f.conversation("G1").Archived)

	f.apply("group_left", map[string]any{"channel": "G1"})
	g = f.conversation("G1")
	assert.False(t, g.Joined)
	assert.Equal(t, store.KindPrivate, g.Kind, "an id-only event keeps the stored kind")
}

func TestDirectAndGroupMessageOpens(t *testing.T) {
	f := newFixture(t)
	f.apply("im_created", map[string]any{"user": "U3", "channel": map[string]any{"id": "D3", "is_im": true, "user": "U3", "created": 1700000000}})
	d := f.conversation("D3")
	assert.Equal(t, store.KindDM, d.Kind)
	assert.Equal(t, "U3", d.DMUserID)
	assert.True(t, d.Joined)

	f.apply("mpim_joined", map[string]any{"channel": map[string]any{"id": "G7", "name": "mpdm-a--b", "is_mpim": true, "is_group": true}})
	m := f.conversation("G7")
	assert.Equal(t, store.KindGroupDM, m.Kind)
	assert.True(t, m.Joined)

	f.write(func(tx *store.TeamTx) error {
		_, err := tx.SetMembership("G7", false)
		return err
	})
	f.apply("mpim_open", map[string]any{"channel": "G7"})
	assert.True(t, f.conversation("G7").Joined, "reopening a known group DM")

	res := f.apply("group_open", map[string]any{"channel": "G404"})
	assert.Equal(t, "G404", res.Unknown, "an unknown id-only open is left to the listing")
}

func TestEveryAppliedKindHasAWatchGroup(t *testing.T) {
	for kind := range Slack().handlers {
		assert.NotEmpty(t, bus.Group(bus.Event{Kind: kind}), kind)
	}
}
