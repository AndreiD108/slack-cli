//go:build smoke

package smoke

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/test/smoke/harness"
)

// TestBootstrapThroughDaemon calls auth.test, conversations.list, and
// users.list through the daemon's transport. Task 010 replaces it with the
// read commands.
func TestBootstrapThroughDaemon(t *testing.T) {
	l := harness.NewLane(t)
	var reply wire.SmokeBootstrap
	require.NoError(t, l.Daemon().Do(t.Context(), client.Call{Method: http.MethodGet, Path: wire.PathSmokeBootstrap}, &reply))

	var who struct {
		TeamID string `json:"team_id"`
		UserID string `json:"user_id"`
	}
	require.NoError(t, json.Unmarshal(reply.AuthTest, &who))
	assert.Equal(t, harness.TeamID, who.TeamID)

	general := false
	for _, raw := range reply.Conversations {
		var page struct {
			Channels []struct {
				IsGeneral bool `json:"is_general"`
			} `json:"channels"`
		}
		require.NoError(t, json.Unmarshal(raw, &page))
		for _, c := range page.Channels {
			general = general || c.IsGeneral
		}
	}
	assert.True(t, general, "conversations.list includes the general channel")

	owner := false
	for _, raw := range reply.Users {
		var page struct {
			Members []struct {
				ID      string `json:"id"`
				IsOwner bool   `json:"is_owner"`
			} `json:"members"`
		}
		require.NoError(t, json.Unmarshal(raw, &page))
		for _, m := range page.Members {
			owner = owner || (m.IsOwner && m.ID == who.UserID)
		}
	}
	assert.True(t, owner, "users.list includes the harness login as the workspace owner")
}
