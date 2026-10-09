package auth_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPurgeWorkspaceTakesNoConsentCode(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1")
	f := e.run("auth", "remove", "acme", "--purge-workspace", "--consent-code", "code-acme").failure(t)
	assert.Equal(t, "usage", f["class"])
	assert.Contains(t, f["next_step"], "without --consent-code")
	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, reg.Logins, 1, "the login stays")
}

func TestPurgeWorkspaceNeedsTheDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1")
	r := e.run("auth", "remove", "acme", "--purge-workspace")
	assert.Equal(t, 8, r.code)
	assert.Equal(t, "daemon", r.failure(t)["class"])
	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Len(t, reg.Logins, 1, "purge never removes the login")
}
