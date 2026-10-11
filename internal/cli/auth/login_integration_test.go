//go:build integration

package auth_test

import (
	"cmp"
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-cli"
	fakeXOXD = "xoxd-Cli/Login+Cookie=="
)

// startDaemon runs the real daemon on e's paths; the CLI and the daemon share
// the system machine identity, as in production. Its Slack clients reach
// slackURL, or a closed local port when empty, never Slack itself.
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
				o.BaseURL, o.Interval = cmp.Or(slackURL, "http://127.0.0.1:1"), time.Millisecond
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

func TestSmokeLoginReachesRunningDaemon(t *testing.T) {
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeFixtures()

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.slack = func(o slackapi.Options) *slackapi.Client {
		o.BaseURL, o.Interval = srv.URL, time.Millisecond
		return slackapi.New(o)
	}
	require.NoError(t, os.MkdirAll(e.paths.ConfigDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(e.paths.ConfigDir, config.SmokeMarker), nil, 0o600))
	e.vars[config.EnvSmoke] = "1"
	e.vars[config.EnvConfigDir] = e.paths.ConfigDir
	e.vars[config.EnvSmokeXOXD] = fakeXOXD
	e.vars[config.EnvSmokeConsent] = "smoke-code"

	login := e.run("auth", "login", "acme-fixture")
	require.Equal(t, 0, login.code, login.stderr)
	assert.Contains(t, login.stdout, "is stored and active")
	assert.Contains(t, login.stdout, "The daemon loaded it.")

	status := e.run("auth", "status").doc(t)
	assert.Equal(t, "acme-fixture.slack.com", status["workspace"])
	assert.Equal(t, "T0000000001", status["team_id"])

	again := e.run("auth", "login", "acme-fixture.slack.com")
	require.Equal(t, 0, again.code, again.stderr)
	assert.Contains(t, again.stdout, "generation 2")

	before, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	e.terminal = func() (ceremony.Prompter, error) {
		return &resetPrompt{answers: []string{"reset-code", "reset-code"}}, nil
	}
	reset := e.run("auth", "reset-consent")
	require.Equal(t, 0, reset.code, reset.stderr)
	after, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, before.Find("acme-fixture").Generation, after.Find("acme-fixture").Generation)
	old := e.run("messages", "send", "C0000000001", "--text", "fixture", "--consent-code", "smoke-code")
	assert.Equal(t, 4, old.code, old.stderr)
	assert.Empty(t, srv.RequestsFor("chat.postMessage"))
	fresh := e.run("messages", "send", "C0000000001", "--text", "fixture", "--consent-code", "reset-code")
	require.Equal(t, 7, fresh.code, fresh.stderr) // The fixture has no chat.postMessage handler.
	assert.Len(t, srv.RequestsFor("chat.postMessage"), 1)
	assert.NotContains(t, reset.stdout, "reset-code")
	removed := e.run("auth", "remove", "acme-fixture", "--consent-code", "reset-code").doc(t)
	daemonState := removed["daemon"].(map[string]any)
	assert.Equal(t, true, daemonState["reloaded"])
	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, reg.Revision, uint64(daemonState["revision"].(float64)), "the daemon loaded the latest revision")
	assert.Empty(t, reg.Logins)
}
