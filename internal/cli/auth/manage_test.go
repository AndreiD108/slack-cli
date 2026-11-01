package auth_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	cliauth "github.com/AndreiD108/slack-cli/internal/cli/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestListEmptyAndPopulated(t *testing.T) {
	e := newEnv(t)
	doc := e.run("auth", "list").doc(t)
	assert.Equal(t, "logins", doc["kind"])
	assert.Nil(t, doc["active"])
	assert.Equal(t, []any{}, doc["logins"])

	e.put("acme", "T1", "U1")
	e.put("beta", "T2", "U2")
	r := e.run("auth", "list")
	doc = r.doc(t)
	assert.Equal(t, "beta", doc["active"], "the newest login becomes active")
	logins := doc["logins"].([]any)
	require.Len(t, logins, 2)
	first := logins[0].(map[string]any)
	assert.Equal(t, "acme", first["name"])
	assert.Equal(t, "acme.slack.com", first["workspace"])
	assert.Equal(t, false, first["active"])
	assert.NotContains(t, r.stdout, "secret", "no session material in summaries")
	assert.NotContains(t, r.stdout, "argon2")
}

func TestStatusPicksArgThenFlagThenActive(t *testing.T) {
	e := newEnv(t)
	assert.Equal(t, "auth", e.run("auth", "status").failure(t)["class"])

	e.put("acme", "T1", "U1")
	e.put("beta", "T2", "U2")
	assert.Equal(t, "beta", e.run("auth", "status").doc(t)["name"])
	assert.Equal(t, "acme", e.run("auth", "status", "--login", "acme").doc(t)["name"])
	assert.Equal(t, "acme", e.run("--login", "beta", "auth", "status", "acme").doc(t)["name"])

	r := e.run("auth", "status", "nope")
	assert.Equal(t, 5, r.code)
	assert.Equal(t, "not_found", r.failure(t)["class"])
}

func TestUseSwitchesActiveAndReportsAbsentDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1")
	e.put("beta", "T2", "U2")

	doc := e.run("auth", "use", "acme").doc(t)
	assert.Equal(t, "login_selected", doc["kind"])
	assert.Equal(t, true, doc["login"].(map[string]any)["active"])
	daemon := doc["daemon"].(map[string]any)
	assert.Equal(t, false, daemon["reloaded"])
	assert.Contains(t, daemon["note"], "the registry is saved")
	assert.Equal(t, config.StartStep(), daemon["next_step"])

	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, "acme", reg.Active)
}

func TestRemoveNeedsTheLoginsConsentCode(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1")
	e.put("beta", "T2", "U2")

	missing := e.run("auth", "remove", "acme")
	assert.Equal(t, 4, missing.code)
	assert.Contains(t, missing.failure(t)["message"], "needs its --consent-code")

	wrong := e.run("auth", "remove", "acme", "--consent-code", "code-beta")
	assert.Equal(t, 4, wrong.code)
	assert.Equal(t, "consent", wrong.failure(t)["class"])

	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	require.NotNil(t, reg.Find("acme"), "a refused removal writes nothing")

	doc := e.run("auth", "remove", "beta", "--consent-code", "code-beta").doc(t)
	assert.Equal(t, "login_removed", doc["kind"])
	assert.Equal(t, "beta", doc["login"].(map[string]any)["name"])

	reg, err = e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Nil(t, reg.Find("beta"))
	assert.Equal(t, "acme", reg.Active, "the one remaining login becomes active")
}

func TestReadsRejectConsentCode(t *testing.T) {
	e := newEnv(t)
	for _, args := range [][]string{{"auth", "list"}, {"auth", "status"}, {"auth", "use", "x"}} {
		r := e.run(append(args, "--consent-code", "x")...)
		assert.Equal(t, 2, r.code, args)
		assert.Contains(t, r.failure(t)["next_step"], "without --consent-code", args)
	}
}

func TestLoginWithoutTerminalOrSmokeRoot(t *testing.T) {
	e := newEnv(t)
	r := e.run("auth", "login", "acme")
	assert.Equal(t, "no terminal in tests", r.failure(t)["message"])

	// Smoke variables without the marker file are ignored.
	e.vars[config.EnvSmoke] = "1"
	e.vars[config.EnvConfigDir] = e.paths.ConfigDir
	e.vars[config.EnvSmokeXOXD] = "xoxd-smoke"
	e.vars[config.EnvSmokeConsent] = "code"
	assert.Equal(t, "no terminal in tests", e.run("auth", "login", "acme").failure(t)["message"])

	require.NoError(t, os.MkdirAll(e.paths.ConfigDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.paths.ConfigDir, config.SmokeMarker), nil, 0o600))
	delete(e.vars, config.EnvSmokeConsent)
	f := e.run("auth", "login", "acme").failure(t)
	assert.Equal(t, "usage", f["class"])
	assert.Contains(t, f["message"], config.EnvSmokeConsent)
}

func TestLoginRejectsBadWorkspaceAndName(t *testing.T) {
	e := newEnv(t)
	assert.Equal(t, "usage", e.run("auth", "login", "http://evil.example.com").failure(t)["class"])
	assert.Contains(t, e.run("auth", "login", "acme", "--name", "Bad Name").failure(t)["message"], "invalid")
}

func TestTerminalRefusesNonTerminal(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "stdin")
	require.NoError(t, err)
	t.Cleanup(func() { _ = f.Close() })
	_, err = cliauth.NewTerminal("slack-cli auth reset-consent", f, os.Stderr)
	require.Error(t, err)
	assert.Equal(t, "usage", string(failure.From(err).Class))
	assert.Contains(t, failure.From(err).NextStep, "run `slack-cli auth reset-consent` in their own terminal")
}
