//go:build integration

package drafts_test

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-files"
	fakeXOXD = "xoxd-Files/Cookie=="
)

// put stores a login with the given session.
func (e *env) put(name, team, user, xoxc, xoxd string) {
	e.t.Helper()
	v, err := authreg.NewConsentVerifier(rand.Reader, "code-"+name)
	require.NoError(e.t, err)
	_, err = e.manager.Put(e.t.Context(), authreg.NewLogin{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: user,
		XOXC: xoxc, XOXD: xoxd, Consent: v,
	})
	require.NoError(e.t, err)
}

// startDaemon runs the real daemon on e's paths with Slack clients pointed at
// slackURL; the CLI and the daemon share the system machine identity.
func startDaemon(t *testing.T, e *env, slackURL string) func() {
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
	stopped := false
	stop := func() {
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	}
	t.Cleanup(stop)
	require.Eventually(t, func() bool { _, err := os.Stat(e.paths.Socket); return err == nil }, 5*time.Second, 10*time.Millisecond)
	return stop
}

// decode requires success and decodes the stdout document into out, zeroed
// first so an omitted field never keeps an earlier value.
func (r result) decode(t *testing.T, out any) {
	t.Helper()
	reflect.ValueOf(out).Elem().SetZero()
	require.Equal(t, 0, r.code, r.stderr)
	require.NoError(t, json.Unmarshal([]byte(r.stdout), out), r.stdout)
}
