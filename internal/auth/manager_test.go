package auth

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

func newLogin(name, team, user, xoxc string) NewLogin {
	return NewLogin{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: user,
		XOXC: xoxc, XOXD: "xoxd-" + name, Consent: sharedVerifier,
	}
}

func TestPutNewThenRelogin(t *testing.T) {
	m := NewManager(newTestStore(t))
	ctx := t.Context()

	first, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-a"))
	require.NoError(t, err)
	assert.False(t, first.Replaced)
	assert.Equal(t, uint64(1), first.Login.Generation)
	assert.True(t, first.Login.Active)
	assert.True(t, first.Login.SyncEnabled)

	_, _, err = m.SetSync(ctx, "acme", false, SyncSettings{})
	require.NoError(t, err)
	marked, err := m.MarkExpired(ctx, "acme", 1, "invalid_auth")
	require.NoError(t, err)
	require.True(t, marked)

	again, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-b"))
	require.NoError(t, err)
	assert.True(t, again.Replaced)
	assert.Equal(t, again.Revision, again.Login.Generation, "the generation is the revision that stored it")
	assert.False(t, again.Login.Expired, "re-login clears expiry")
	assert.False(t, again.Login.SyncEnabled, "re-login keeps the sync flag")

	reg, err := m.Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, "xoxc-b", reg.Find("acme").XOXC)
}

func TestPutRefusesSecondUserOrNameForTeam(t *testing.T) {
	m := NewManager(newTestStore(t))
	ctx := t.Context()
	_, err := m.Put(ctx, newLogin("acme", "T1", "U1", "xoxc-a"))
	require.NoError(t, err)

	tests := map[string]struct {
		in   NewLogin
		want string
	}{
		"other user, same name":    {newLogin("acme", "T1", "U2", "x"), "auth remove acme"},
		"other user, other name":   {newLogin("acme2", "T1", "U2", "x"), "auth remove acme"},
		"same user, other name":    {newLogin("acme2", "T1", "U1", "x"), "--name acme"},
		"name taken by other team": {newLogin("acme", "T9", "U1", "x"), "another --name"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := m.Put(ctx, tc.in)
			f := failure.From(err)
			assert.Equal(t, failure.Usage, f.Class)
			assert.Contains(t, f.NextStep, tc.want)
		})
	}
	reg, err := m.Load(ctx)
	require.NoError(t, err)
	require.Len(t, reg.Logins, 1)
	assert.Equal(t, uint64(1), reg.Find("acme").Generation)
}

func TestUseRemoveAndResolve(t *testing.T) {
	m := NewManager(newTestStore(t))
	ctx := t.Context()
	_, err := m.Put(ctx, newLogin("acme", "T1", "U1", "x"))
	require.NoError(t, err)
	_, err = m.Put(ctx, newLogin("beta", "T2", "U1", "y"))
	require.NoError(t, err)
	_, err = m.Put(ctx, newLogin("gamma", "T3", "U1", "z"))
	require.NoError(t, err)

	s, _, err := m.Use(ctx, "acme")
	require.NoError(t, err)
	assert.True(t, s.Active)
	_, _, err = m.Use(ctx, "nope")
	assert.Equal(t, failure.NotFound, failure.From(err).Class)

	removed, _, err := m.Remove(ctx, "acme", allow)
	require.NoError(t, err)
	assert.True(t, removed.Active)
	reg, err := m.Load(ctx)
	require.NoError(t, err)
	assert.Empty(t, reg.Active, "two remain, none chosen")
	_, err = reg.Resolve("")
	f := failure.From(err)
	assert.Equal(t, failure.Auth, f.Class)
	assert.Contains(t, f.NextStep, "auth use")

	_, _, err = m.Remove(ctx, "beta", allow)
	require.NoError(t, err)
	reg, err = m.Load(ctx)
	require.NoError(t, err)
	assert.Equal(t, "gamma", reg.Active, "the last login becomes active")

	_, _, err = m.Remove(ctx, "gamma", allow)
	require.NoError(t, err)
	reg, err = m.Load(ctx)
	require.NoError(t, err)
	_, err = reg.Resolve("")
	assert.Contains(t, failure.From(err).NextStep, "auth login")
}

func allow(*Login) error { return nil }

func TestRemoveAuthorizesTheStoredLogin(t *testing.T) {
	m := NewManager(newTestStore(t))
	ctx := t.Context()
	_, err := m.Put(ctx, newLogin("acme", "T1", "U1", "x"))
	require.NoError(t, err)

	refused := failure.New(failure.Consent, "no", "ask")
	var judged string
	_, _, err = m.Remove(ctx, "acme", func(l *Login) error { judged = l.XOXC; return refused })
	require.ErrorIs(t, err, refused)
	assert.Equal(t, "x", judged)
	reg, err := m.Load(ctx)
	require.NoError(t, err)
	require.NotNil(t, reg.Find("acme"), "a refused removal writes nothing")
}

func TestRecreatedLoginNeverReusesAGeneration(t *testing.T) {
	m := NewManager(newTestStore(t))
	ctx := t.Context()
	first, err := m.Put(ctx, newLogin("acme", "T1", "U1", "x"))
	require.NoError(t, err)
	_, _, err = m.Remove(ctx, "acme", allow)
	require.NoError(t, err)
	second, err := m.Put(ctx, newLogin("acme", "T1", "U1", "x2"))
	require.NoError(t, err)
	assert.Greater(t, second.Login.Generation, first.Login.Generation)

	marked, err := m.MarkExpired(ctx, "acme", first.Login.Generation, "invalid_auth")
	require.NoError(t, err)
	assert.False(t, marked, "a rejection of the removed login's session leaves the new one alone")
}

func TestMarkExpiredIgnoresStaleGeneration(t *testing.T) {
	m := NewManager(newTestStore(t))
	ctx := t.Context()
	_, err := m.Put(ctx, newLogin("acme", "T1", "U1", "x"))
	require.NoError(t, err)
	_, err = m.Put(ctx, newLogin("acme", "T1", "U1", "x2"))
	require.NoError(t, err)

	marked, err := m.MarkExpired(ctx, "acme", 1, "invalid_auth")
	require.NoError(t, err)
	assert.False(t, marked, "generation 1 was replaced")
	marked, err = m.MarkExpired(ctx, "gone", 1, "invalid_auth")
	require.NoError(t, err)
	assert.False(t, marked)

	marked, err = m.MarkExpired(ctx, "acme", 2, "token_revoked")
	require.NoError(t, err)
	assert.True(t, marked)
	reg, err := m.Load(ctx)
	require.NoError(t, err)
	l := reg.Find("acme")
	f := ExpiredError(l.Name, l.Workspace, l.Expired.Reason)
	assert.Equal(t, failure.Auth, f.Class)
	assert.Contains(t, f.Message, "token_revoked")
	assert.Equal(t, "ask the human to run `slack-cli auth login acme.slack.com`; agents cannot log in", f.NextStep)
}

func TestVerifyConsent(t *testing.T) {
	l := testLogin("acme", "T1", "U1")
	require.NoError(t, VerifyConsent(&l, "consent-1"))
	f := failure.From(VerifyConsent(&l, "wrong"))
	assert.Equal(t, failure.Consent, f.Class)
	assert.NotContains(t, f.Message, "wrong")
}

func TestNormalizeWorkspace(t *testing.T) {
	good := map[string]string{
		"acme":                            "acme.slack.com",
		"ACME.slack.com":                  "acme.slack.com",
		"https://acme.slack.com/":         "acme.slack.com",
		"https://acme.slack.com/archives": "acme.slack.com",
		"big.enterprise.slack.com":        "big.enterprise.slack.com",
	}
	for in, want := range good {
		got, err := NormalizeWorkspace(in)
		require.NoError(t, err, in)
		assert.Equal(t, want, got, in)
	}
	for _, in := range []string{
		"", "acme.example.com", "http://acme.slack.com", "https://acme.slack.com:8443",
		"app.slack.com", "https://user@acme.slack.com", "-bad", "slack.com",
	} {
		_, err := NormalizeWorkspace(in)
		assert.Equal(t, failure.Usage, failure.From(err).Class, in)
	}
	assert.Equal(t, "big", DefaultName("big.enterprise.slack.com"))
}
