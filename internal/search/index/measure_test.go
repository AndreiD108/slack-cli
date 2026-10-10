//go:build measure

package index

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/store"
)

func measureTeam(t *testing.T) string {
	t.Helper()
	team := os.Getenv("SLACK_CLI_MEASURE_TEAM")
	require.NotEmpty(t, team, "set SLACK_CLI_MEASURE_TEAM for the external archive copy")
	return team
}

// TestMeasureRebuild runs the chunker version check and a full drain on the
// archive copy, then prints chunks per tier and the classified
// conversations: the cost and the result of the upgrade the live install
// will go through.
func TestMeasureRebuild(t *testing.T) {
	team := measureTeam(t)
	dir := filepath.Join(os.Getenv("HOME"), "tmp", "slack-cli-measure")
	st, err := store.Open(context.Background(), store.Options{Dir: dir})
	require.NoError(t, err)
	defer st.Close()
	ctx := context.Background()
	ix := New(st, slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo})))
	start := time.Now()
	require.NoError(t, ix.CheckVersions(ctx))
	require.NoError(t, ix.Drain(ctx))
	fmt.Printf("rebuild: %s\n", time.Since(start).Round(time.Second))
	rows, err := st.Reader().QueryContext(ctx, `SELECT tier, COUNT(*), SUM(LENGTH(text)) FROM chunks WHERE team_id = ? GROUP BY tier`, team)
	require.NoError(t, err)
	for rows.Next() {
		var tier string
		var n, bytes int
		require.NoError(t, rows.Scan(&tier, &n, &bytes))
		fmt.Printf("tier %-10s %8d chunks %12d bytes\n", tier, n, bytes)
	}
	require.NoError(t, rows.Err())
	rows.Close()
	var backlog int
	require.NoError(t, st.Reader().QueryRowContext(ctx, `SELECT COUNT(*) FROM embed_backlog`).Scan(&backlog))
	fmt.Printf("embed backlog: %d\n", backlog)
	rows, err = st.Reader().QueryContext(ctx, `SELECT id, name FROM conversations WHERE team_id = ? AND monitoring_auto = 1`, team)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id, name string
		require.NoError(t, rows.Scan(&id, &name))
		fmt.Printf("monitoring: %s %s\n", id, name)
	}
	require.NoError(t, rows.Err())
}

// TestMeasureMonitoringRule opens the live archive copy (migrating it) and
// prints every conversation's bot-post share next to the rule's verdict,
// highest share first, so the threshold can be judged against real channels.
func TestMeasureMonitoringRule(t *testing.T) {
	team := measureTeam(t)
	dir := filepath.Join(os.Getenv("HOME"), "tmp", "slack-cli-measure")
	st, err := store.Open(context.Background(), store.Options{Dir: dir})
	require.NoError(t, err)
	defer st.Close()
	rows, err := st.Reader().QueryContext(context.Background(), `SELECT c.id, c.name, c.monitoring, c.monitoring_auto,
		COUNT(m.ts), COALESCE(SUM(m.bot_post), 0)
		FROM conversations c LEFT JOIN messages m ON m.team_id = c.team_id AND m.conversation_id = c.id AND m.deleted = 0
		WHERE c.team_id = ? GROUP BY c.id HAVING COUNT(m.ts) >= 20
		ORDER BY CAST(COALESCE(SUM(m.bot_post), 0) AS REAL) / COUNT(m.ts) DESC LIMIT 15`, team)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id, name, setting string
		var auto bool
		var messages, bots int
		require.NoError(t, rows.Scan(&id, &name, &setting, &auto, &messages, &bots))
		fmt.Printf("%-12s %-45s %7d msgs %6.1f%% bot  rule=%-5t setting=%s auto=%t\n",
			id, name, messages, 100*float64(bots)/float64(messages), monitoring(messages, bots), setting, auto)
	}
	require.NoError(t, rows.Err())
}
