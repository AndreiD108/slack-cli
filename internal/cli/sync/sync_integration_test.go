//go:build integration

package sync_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-sync"
	fakeXOXD = "xoxd-Sync/Cookie=="
)

// startDaemon runs the real daemon on e's paths with Slack clients pointed at
// slackURL; the CLI and the daemon share the system machine identity.
func startDaemon(t *testing.T, e *env, slackURL string) {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	e.paths.Socket = filepath.Join(sockDir, "d.sock")
	e.manager = authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: e.paths.ConfigDir}))
	t.Setenv(config.EnvSocket, e.paths.Socket)
	t.Setenv(config.EnvConfigDir, e.paths.ConfigDir)
	t.Setenv(config.EnvDataDir, e.paths.DataDir)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Options{
			Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			NewClient: func(o slackapi.Options) *slackapi.Client {
				o.BaseURL, o.Interval = slackURL, time.Millisecond
				return slackapi.New(o)
			},
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	require.Eventually(t, func() bool { _, err := os.Stat(e.paths.Socket); return err == nil }, 5*time.Second, 10*time.Millisecond)
}

func (e *env) status(t *testing.T, args ...string) wire.SyncStatus {
	t.Helper()
	r := e.run(append([]string{"sync", "status"}, args...)...)
	require.Equal(t, 0, r.code, r.stderr)
	var s wire.SyncStatus
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &s))
	return s
}

func parseTS(t *testing.T, ts string) float64 {
	t.Helper()
	f, err := strconv.ParseFloat(ts, 64)
	require.NoError(t, err)
	return f
}

func TestSyncStatusThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0SYNC", "U0SYNC")
	ws.Plan = "std"
	now := time.Now()
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-48 * time.Hour).Unix()})
	ws.AddConversation(fakeslack.SimConversation{ID: "C2", Name: "elsewhere", Kind: "channel", Created: now.Unix()})
	for i := range 5 {
		ws.Post("C1", fakeslack.SimMessage{TS: fmt.Sprintf("%d.%06d", now.Add(-time.Hour).Unix(), i), User: "U0SYNC"})
	}
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0SYNC", "U0SYNC", fakeXOXC, fakeXOXD)
	e.put("other", "T0OTHER", "U0OTHER", "xoxc-other", "xoxd-other")
	require.Equal(t, 0, e.run("sync", "disable", "--login", "other").code)

	var sim wire.SyncLogin
	require.Eventually(t, func() bool {
		sim = e.status(t, "--login", "sim").Logins[0]
		return sim.State == wire.SyncIdle
	}, 10*time.Second, 20*time.Millisecond)
	assert.Equal(t, "T0SYNC", sim.TeamID)
	assert.Equal(t, []wire.SyncSegment{
		{UntilDays: 7, SyncProgress: wire.SyncProgress{Done: 1}},
		{UntilDays: 30, SyncProgress: wire.SyncProgress{Done: 1}},
		{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 1, Exhausted: 1}},
	}, sim.Tiers.Segments)
	assert.Equal(t, wire.SyncProgress{Done: 1, Exhausted: 1}, sim.Tiers.Unjoined.History)
	assert.Equal(t, "24h", sim.Tiers.Unjoined.RescanEvery)
	assert.NotEmpty(t, sim.Tiers.Unjoined.OldestRescanAt)
	assert.Equal(t, int64(5), sim.Messages)
	assert.InDelta(t, float64(now.Add(-time.Hour).Unix()), parseTS(t, sim.OldestTS), 5, "exhausted coverage reaches the oldest message")
	assert.Equal(t, int64(1), sim.PaceIntervalMS)
	assert.Nil(t, sim.LastError)

	all := e.status(t)
	require.Len(t, all.Logins, 2, "without --login every login is reported")
	byName := map[string]wire.SyncLogin{}
	for _, l := range all.Logins {
		byName[l.Login] = l
	}
	assert.Equal(t, wire.SyncDisabled, byName["other"].State)
	assert.Contains(t, byName["other"].NextStep, "sync enable --login other")

	doc := e.run("sync", "disable", "--login", "sim").doc(t)
	assert.Equal(t, true, doc["daemon"].(map[string]any)["reloaded"])
	assert.Equal(t, wire.SyncDisabled, e.status(t, "--login", "sim").Logins[0].State)
	assert.Equal(t, int64(5), e.status(t, "--login", "sim").Logins[0].Messages, "the archive stays")

	r := e.run("sync", "status", "--login", "nope")
	assert.Equal(t, "not_found", r.failure(t)["class"])
}

func TestHistoryCapStopsTheCrawlAndARaiseResumesIt(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0CAP", "U0CAP")
	ws.Plan = "std"
	now := time.Now()
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-400 * 24 * time.Hour).Unix()})
	post := func(n int, back, until time.Duration) {
		for i := range n {
			at := now.Add(-back + (back-until)/time.Duration(n)*time.Duration(i))
			ws.Post("C1", fakeslack.SimMessage{TS: fmt.Sprintf("%d.%06d", at.Unix(), i), User: "U0CAP"})
		}
	}
	post(5, time.Hour, 0)
	post(50, 59*24*time.Hour, 31*24*time.Hour)
	post(50, 119*24*time.Hour, 61*24*time.Hour)
	post(50, 400*24*time.Hour, 121*24*time.Hour)
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0CAP", "U0CAP", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable", "--login", "sim").code, "loads the login into the daemon")
	idle := func() wire.SyncLogin {
		var sim wire.SyncLogin
		require.Eventually(t, func() bool {
			sim = e.status(t, "--login", "sim").Logins[0]
			return sim.State == wire.SyncIdle
		}, 10*time.Second, 20*time.Millisecond)
		return sim
	}
	sim := idle()
	assert.Equal(t, int64(55), sim.Messages, "nothing below the 60-day floor is stored")
	assert.Equal(t, int64(60), sim.HistoryDays)
	assert.InDelta(t, float64(now.Add(-60*24*time.Hour).Unix()), parseTS(t, sim.HistoryFloorTS), 5)
	assert.Equal(t, sim.HistoryFloorTS, sim.OldestTS, "coverage reaches the floor")
	assert.Equal(t, wire.SyncSegment{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 1, Capped: 1}}, lastSegment(sim),
		"a capped conversation counts as done")

	assert.NotContains(t, e.run("messages", "history", "C1", "--limit", "1").doc(t), "freshness",
		"a conversation capped at the floor is not hydrating")

	doc := e.run("sync", "enable", "--history-days", "120").doc(t)
	assert.Equal(t, true, doc["daemon"].(map[string]any)["reloaded"])
	require.Eventually(t, func() bool {
		return e.status(t, "--login", "sim").Logins[0].Messages == 105
	}, 10*time.Second, 20*time.Millisecond, "raising the cap fetches down to the new floor")
	sim = idle()
	assert.Equal(t, int64(120), sim.HistoryDays)
	assert.InDelta(t, float64(now.Add(-120*24*time.Hour).Unix()), parseTS(t, sim.HistoryFloorTS), 5)
	assert.Equal(t, wire.SyncSegment{UntilDays: 120, SyncProgress: wire.SyncProgress{Done: 1, Capped: 1}}, lastSegment(sim),
		"capped again at the new floor")
	assert.NotContains(t, e.run("messages", "history", "C1", "--limit", "1").doc(t), "freshness",
		"capped again at the raised floor")

	e.run("sync", "enable", "--history-days", "60").doc(t)
	sim = idle()
	assert.Equal(t, int64(105), sim.Messages, "lowering deletes nothing")
	assert.Equal(t, int64(60), sim.HistoryDays)
	assert.Equal(t, wire.SyncSegment{UntilDays: 60, SyncProgress: wire.SyncProgress{Done: 1, Capped: 1}}, lastSegment(sim),
		"coverage below a lowered floor stays done")
}

func lastSegment(l wire.SyncLogin) wire.SyncSegment {
	return l.Tiers.Segments[len(l.Tiers.Segments)-1]
}
