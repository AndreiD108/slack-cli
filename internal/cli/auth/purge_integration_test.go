//go:build integration

package auth_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
)

// A second user on a team the archive holds is blocked until the purge;
// the purge frees the team and the daemon binds it to the new user.
func TestPurgeWorkspaceFreesTeamForNewUser(t *testing.T) {
	e := newEnv(t)
	startDaemon(t, e, "")
	e.put("first", "T1", "U1")
	require.Equal(t, true, e.run("auth", "use", "first").doc(t)["daemon"].(map[string]any)["reloaded"])

	_, _, err := e.manager.Remove(t.Context(), "first", func(*authreg.Login) error { return nil })
	require.NoError(t, err)
	e.put("second", "T1", "U2")
	require.Equal(t, true, e.run("auth", "use", "second").doc(t)["daemon"].(map[string]any)["reloaded"])

	purged := e.run("auth", "remove", "second", "--purge-workspace").doc(t)
	assert.Equal(t, "workspace_purged", purged["kind"])
	assert.Equal(t, "second", purged["login"])
	assert.Equal(t, "T1", purged["team_id"])
	deleted := purged["deleted"].(map[string]any)
	assert.InDelta(t, 1, deleted["login_bindings"], 0, "the first user's binding")
	assert.InDelta(t, 1, deleted["workspaces"], 0)

	// The daemon rebound the team to the second user: a second purge finds
	// that binding.
	again := e.run("auth", "remove", "second", "--purge-workspace").doc(t)
	assert.InDelta(t, 1, again["deleted"].(map[string]any)["login_bindings"], 0)

	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	require.Len(t, reg.Logins, 1)
	assert.Equal(t, "second", reg.Logins[0].Name, "purge keeps the login")

	f := e.run("auth", "remove", "nobody", "--purge-workspace").failure(t)
	assert.Equal(t, "not_found", f["class"])
}
