package sync

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
)

func TestFeedLiveAfterListingsListsAgain(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: e.now.Unix()})
	c := e.run(1)

	plan := func() []Unit {
		c.mu.Lock()
		defer c.mu.Unlock()
		units, _ := c.planListing()
		return units
	}
	c.mu.Lock()
	listed, users := c.listedAt, c.usersListedAt
	c.mu.Unlock()
	require.False(t, listed.IsZero(), "bootstrap lists conversations")
	require.False(t, users.IsZero(), "bootstrap lists users")
	assert.Empty(t, plan(), "feed off: nothing to list again before the hourly refresh")

	c.setLive(true)
	units := plan()
	require.Len(t, units, 1)
	r := units[0].(*refresh)
	assert.True(t, r.conversations)
	assert.True(t, r.users, "the feed went live after both listings started")
	for done := false; !done; {
		var err error
		done, err = r.Step(t.Context())
		require.NoError(t, err)
	}
	st := ReadState{LiveSince: c.liveSince, ListedAt: c.listedAt, UsersListedAt: c.usersListedAt}
	assert.False(t, st.ListedAt.Before(st.LiveSince))
	assert.False(t, st.UsersListedAt.Before(st.LiveSince))
	assert.Empty(t, plan(), "both directories listed since the feed went live")

	c.setLive(false)
	c.setLive(true)
	units = plan()
	require.Len(t, units, 1, "a reconnect lists again")
}

func TestGroupDMMembersReadOnce(t *testing.T) {
	e := newEnv(t)
	e.ws.AddUser("U2")
	e.ws.AddConversation(fakeslack.SimConversation{
		ID: "M1", Name: "mpdm-sim--two-1", Kind: "mpim", Members: []string{testUser, "U2"}, Created: e.now.Unix(),
	})
	e.ws.AddConversation(fakeslack.SimConversation{ID: "M2", Name: "mpdm-x--y-1", Kind: "mpim", Created: e.now.Unix()})
	c := e.run(1)
	assert.Equal(t, 2, e.count("SELECT COUNT(*) FROM conversation_members WHERE conversation_id = 'M1'"))
	assert.Zero(t, e.count("SELECT COUNT(*) FROM conversation_members WHERE conversation_id = 'M2'"))
	require.Len(t, e.srv.RequestsFor("conversations.members"), 2, "each group DM asked once; an empty answer is not retried")

	runSched(t, c.sched, idle(c.sched))
	assert.Len(t, e.srv.RequestsFor("conversations.members"), 2, "stored members are not read again")
}
