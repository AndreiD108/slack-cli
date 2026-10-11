//go:build smoke

package smoke

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

func testLoginFromSmokeCookie(t *testing.T) {
	l := harness.NewLane(t)
	login := string(l.Login.Stdout)
	assert.Contains(t, login, "is stored and active")
	assert.Contains(t, login, "The daemon loaded it.")

	status := l.Doc("auth", "status")
	assert.Equal(t, "login", status["kind"])
	assert.Equal(t, harness.TeamID, status["team_id"])
	assert.Equal(t, harness.Workspace, status["workspace"])
	assert.Equal(t, false, status["expired"])
	assert.Equal(t, true, status["active"])

	list := l.Doc("auth", "list")
	logins, ok := list["logins"].([]any)
	require.True(t, ok, "auth list has a logins array")
	assert.Len(t, logins, 1, "the run registry holds only the smoke login")
	assert.Equal(t, status["name"], list["active"])

	health, err := l.Daemon().Health(t.Context())
	require.NoError(t, err)
	assert.Equal(t, ipc.Protocol, health.Protocol)
	l.Doc("sync", "disable")
	l.Cleanup("restore sync", func(ctx context.Context) error { _, err := l.Exec(ctx, "sync", "enable"); return err })
	require.NoError(t, l.CheckRenewal(t.Context()))
	renewed := l.Doc("auth", "status")
	assert.Equal(t, false, renewed["sync_enabled"])
	assert.Equal(t, status["history_floor_at"], renewed["history_floor_at"])
	assert.Equal(t, status["history_days"], renewed["history_days"])
	l.Doc("sync", "enable")
}
