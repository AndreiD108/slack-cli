package session

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func putUser(t *testing.T, am *auth.Manager, name, team, user string) {
	t.Helper()
	_, err := am.Put(t.Context(), auth.NewLogin{
		Name: name, Workspace: "acme.slack.com", TeamID: team, UserID: user,
		XOXC: "xoxc-" + name, XOXD: "xoxd-" + name, Consent: verifier,
	})
	require.NoError(t, err)
}

func TestSecondUserOnBoundTeamIsBlockedUntilPurge(t *testing.T) {
	m, am, tr := setup(t)
	putUser(t, am, "first", "T1", "U1")
	reload(t, m)
	waitRunning(t, tr, "first", 1)
	rt, err := m.Login("first")
	require.NoError(t, err)
	require.NoError(t, m.opts.Store.WriteTeam(t.Context(), rt.Scope(), func(tx *store.TeamTx) error {
		return tx.UpsertUser(store.User{ID: "U1"})
	}))

	_, _, err = am.Remove(t.Context(), "first", func(*auth.Login) error { return nil })
	require.NoError(t, err)
	putUser(t, am, "second", "T1", "U2")
	reload(t, m)
	waitRunning(t, tr, "first", 0)
	waitRunning(t, tr, "second", 0)

	_, err = m.Login("second")
	f := failure.From(err)
	assert.Equal(t, failure.Auth, f.Class)
	assert.Contains(t, f.Message, "belongs to user U1")
	assert.Equal(t, "run `slack-cli auth remove second --purge-workspace` to delete that archive; \"second\" then syncs from scratch", f.NextStep)

	reload(t, m)
	_, err = m.Login("second")
	require.Error(t, err, "a reload keeps the login blocked")

	p, err := m.PurgeWorkspace(t.Context(), "second")
	require.NoError(t, err)
	assert.Equal(t, "T1", p.TeamID)
	assert.Equal(t, int64(1), p.Deleted["users"])
	assert.Equal(t, int64(1), p.Deleted["login_bindings"])
	waitRunning(t, tr, "second", 1)
	rt, err = m.Login("second")
	require.NoError(t, err)
	require.NoError(t, m.opts.Store.WriteTeam(t.Context(), rt.Scope(), func(*store.TeamTx) error { return nil }),
		"the purged team is bound to the new user's generation")
}

// The daemon misses the removal: the same login name returns as another
// user of the same team.
func TestSameNameNewUserGetsNewRuntime(t *testing.T) {
	m, am, tr := setup(t)
	putUser(t, am, "acme", "T1", "U1")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)

	_, _, err := am.Remove(t.Context(), "acme", func(*auth.Login) error { return nil })
	require.NoError(t, err)
	putUser(t, am, "acme", "T1", "U2")
	reload(t, m)
	waitRunning(t, tr, "acme", 0)
	_, err = m.Login("acme")
	assert.Equal(t, failure.Auth, failure.From(err).Class, "U1's archive blocks U2")

	_, err = m.PurgeWorkspace(t.Context(), "acme")
	require.NoError(t, err)
	rt, err := m.Login("acme")
	require.NoError(t, err)
	assert.Equal(t, "U2", rt.UserID())
	waitRunning(t, tr, "acme", 1)
}

func TestReloginMovesWriteScope(t *testing.T) {
	m, am, _ := setup(t)
	putUser(t, am, "acme", "T1", "U1")
	reload(t, m)
	rt, err := m.Login("acme")
	require.NoError(t, err)
	old := rt.Scope()

	putUser(t, am, "acme", "T1", "U1")
	reload(t, m)
	assert.Greater(t, rt.Scope().Generation, old.Generation)
	err = m.opts.Store.WriteTeam(t.Context(), old, func(*store.TeamTx) error { return nil })
	require.ErrorIs(t, err, store.ErrStaleGeneration)
	require.NoError(t, m.opts.Store.WriteTeam(t.Context(), rt.Scope(), func(*store.TeamTx) error { return nil }))
}

func TestPurgeUnknownLogin(t *testing.T) {
	m, _, _ := setup(t)
	reload(t, m)
	_, err := m.PurgeWorkspace(t.Context(), "nobody")
	assert.Equal(t, failure.NotFound, failure.From(err).Class)
}

func TestPurgeRestartsTheBoundOwner(t *testing.T) {
	m, am, tr := setup(t)
	putUser(t, am, "acme", "T1", "U1")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	_, err := m.PurgeWorkspace(t.Context(), "acme")
	require.NoError(t, err)
	waitRunning(t, tr, "acme", 1)
	_, starts := tr.count("acme")
	assert.Equal(t, 2, starts, "services stop during the purge and start after it")
}

func TestMaintainRunsWithEveryServiceStoppedAndRestartsOnFailure(t *testing.T) {
	m, am, tr := setup(t)
	putUser(t, am, "acme", "T1", "U1")
	putUser(t, am, "beta", "T2", "U2")
	reload(t, m)
	waitRunning(t, tr, "acme", 1)
	waitRunning(t, tr, "beta", 1)

	boom := failure.New(failure.Internal, "boom", "retry")
	ctx, cancel := context.WithCancel(t.Context())
	err := m.Maintain(ctx, func(ctx context.Context) error {
		cancel()
		a, _ := tr.count("acme")
		b, _ := tr.count("beta")
		assert.Zero(t, a+b, "every login's services are stopped while fn runs")
		assert.NoError(t, ctx.Err(), "a dropped caller does not cancel the maintenance")
		return boom
	})
	require.ErrorIs(t, err, boom)
	waitRunning(t, tr, "acme", 1)
	waitRunning(t, tr, "beta", 1)
	_, starts := tr.count("acme")
	assert.Equal(t, 2, starts, "services start again after a failed fn")
}
