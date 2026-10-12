package sync

import (
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/personal"
)

func planned(units []Unit) map[string]Class {
	out := map[string]Class{}
	for _, u := range units {
		out[u.Key()] = u.Class()
	}
	return out
}

func TestFirstRunRefreshesEveryOrganizationResource(t *testing.T) {
	e := newEnv(t)
	e.srv.ServePersonal(e.ws)
	e.srv.ServeDrafts(e.ws)
	e.ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true})
	_, err := e.login.client.CreateSection(t.Context(), "work", "")
	require.NoError(t, err)

	c := e.crawl(2)
	c.mu.Lock()
	units, _ := c.planPersonal()
	c.mu.Unlock()
	assert.Equal(t, map[string]Class{
		"personal/saved": ClassBootstrap, "personal/read_markers": ClassBootstrap, "personal/sections": ClassBootstrap, "personal/drafts": ClassBootstrap,
	}, planned(units), "the first refresh of a run is bootstrap class")

	runSched(t, c.sched, idle(c.sched))
	c.mu.Lock()
	assert.Len(t, c.refreshedAt, len(personal.Resources))
	c.mu.Unlock()
	assert.Equal(t, 4, e.count(`SELECT COUNT(*) FROM sections WHERE team_id = ?`, testTeam))
	assert.Equal(t, "0000000000.000000", e.marker("C1"))

	c.mu.Lock()
	units, wake := c.planPersonal()
	c.mu.Unlock()
	assert.Empty(t, units)
	assert.WithinDuration(t, time.Now().Add(personal.DraftRefreshInterval), wake, time.Second)
}

func TestStaleOrLiveAfterRefreshPlansARefreshClassUnit(t *testing.T) {
	e := newEnv(t)
	c := e.crawl(1)
	start := time.Now()
	for _, res := range personal.Resources {
		c.refreshedAt[res] = start
	}

	assert.False(t, c.refreshKind("message"), "message kinds are repaired by gaps, not refreshes")
	assert.True(t, c.refreshKind(personal.KindChannelMarked))
	c.mu.Lock()
	units, _ := c.planPersonal()
	c.mu.Unlock()
	assert.Equal(t, map[string]Class{"personal/read_markers": ClassRefresh}, planned(units))

	delete(c.stale, personal.Markers)
	c.live, c.liveSince = true, start.Add(time.Second)
	c.mu.Lock()
	units, _ = c.planPersonal()
	c.mu.Unlock()
	assert.Len(t, units, len(personal.Resources), "changes while the feed was down were not applied")

	c.liveSince = start
	c.refreshedAt[personal.Saved] = start.Add(-PersonalRefresh)
	c.mu.Lock()
	units, _ = c.planPersonal()
	c.mu.Unlock()
	assert.Equal(t, map[string]Class{"personal/saved": ClassRefresh}, planned(units), "older than the refresh period")
}

func TestUnappliedEventHidesTheRefreshUntilALaterOneCompletes(t *testing.T) {
	e := newEnv(t) // personal methods unknown until served below
	c := e.crawl(1)
	for _, res := range personal.Resources {
		c.refreshedAt[res] = time.Now()
	}
	confirmed := func() map[string]time.Time {
		c.mu.Lock()
		defer c.mu.Unlock()
		return c.confirmedRefreshes()
	}
	refresh := func() {
		u := &personalUnit{c: c, resource: personal.Markers, class: ClassRefresh, r: personal.NewRefresher(personal.Markers, c.login.UserID())}
		for done := false; !done; {
			var err error
			done, err = u.Step(t.Context())
			require.NoError(t, err)
		}
	}

	require.True(t, c.refreshKind(personal.KindChannelMarked))
	assert.NotContains(t, confirmed(), personal.Markers, "reads do not call markers current while an event is unapplied")
	assert.Contains(t, confirmed(), personal.Saved)

	refresh()
	assert.NotContains(t, confirmed(), personal.Markers, "a refused repair leaves it unconfirmed")

	e.srv.ServePersonal(e.ws)
	time.Sleep(time.Millisecond)
	refresh()
	assert.Contains(t, confirmed(), personal.Markers, "a refresh begun after the event confirms it again")
}

func TestRefusedResourceIsNotRetriedThisRun(t *testing.T) {
	e := newEnv(t) // serves no personal method: Slack answers unknown_method
	c := e.run(2)
	c.mu.Lock()
	defer c.mu.Unlock()
	assert.Empty(t, c.refreshedAt)
	assert.Len(t, c.unavailable, len(personal.Resources))
	units, _ := c.planPersonal()
	assert.Empty(t, units)
	assert.Len(t, e.srv.RequestsFor("saved.list"), 1)
}

func TestDraftPollPreemptsHistoryBacklog(t *testing.T) {
	e := newEnv(t)
	c := e.crawl(1)
	now := time.Now()
	for _, resource := range personal.Resources {
		c.refreshedAt[resource] = now
	}
	c.refreshedAt[personal.Drafts] = now.Add(-personal.DraftRefreshInterval - time.Second)
	c.mu.Lock()
	units, _ := c.planPersonal()
	c.mu.Unlock()
	require.Len(t, units, 1)
	assert.Equal(t, "personal/drafts", units[0].Key())
	assert.Equal(t, ClassBootstrap, units[0].Class())
	assert.Less(t, units[0].Class(), ClassWindow)
	assert.Less(t, units[0].Class(), ClassFull)
	assert.Less(t, units[0].Class(), ClassUnjoined)
}

func TestDraftTransientRefusalRemainsRetryable(t *testing.T) {
	e := newEnv(t)
	e.srv.ServeDrafts(e.ws)
	e.srv.Inject("drafts.list", fakeslack.SlackError("temporarily_unavailable"))
	c := e.crawl(1)
	u := &personalUnit{c: c, resource: personal.Drafts, class: ClassBootstrap, r: personal.NewRefresher(personal.Drafts, c.login.UserID())}
	done, err := u.Step(t.Context())
	require.Error(t, err)
	assert.False(t, done)
	assert.False(t, c.unavailable[personal.Drafts])
	done, err = u.Step(t.Context())
	require.NoError(t, err)
	assert.True(t, done)
	assert.Contains(t, c.refreshedAt, personal.Drafts)
}

func (e *env) marker(conv string) string {
	e.t.Helper()
	m, _, err := userstate.GetReadMarker(e.store, e.t.Context(), testTeam, conv, "")
	require.NoError(e.t, err)
	return m.LastRead
}
