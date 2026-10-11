//go:build smoke && smoke_browser

package smoke

import (
	"context"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/test/smoke/harness"
	"github.com/stretchr/testify/require"
)

func TestGuidedAuthentication(t *testing.T) {
	l := harness.NewLane(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Minute)
	defer cancel()
	before := l.Doc("auth", "status")
	require.NoError(t, l.GuidedLogin(ctx))
	after := l.Doc("auth", "status")
	require.Equal(t, before["team_id"], after["team_id"])
	require.Equal(t, before["user_id"], after["user_id"])
	require.Greater(t, after["generation"].(float64), before["generation"].(float64))
	require.Equal(t, before["history_floor_at"], after["history_floor_at"])
}
