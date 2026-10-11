//go:build integration

package auth_test

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

func TestStatusFailureDoesNotUndoSuccessfulLogin(t *testing.T) {
	for _, status := range []int{http.StatusServiceUnavailable, http.StatusOK} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			e := newEnv(t)
			fake := fakeslack.New(fakeXOXC, fakeXOXD)
			defer fake.Close()
			fake.ServeFixtures()
			e.slack = func(o slackapi.Options) *slackapi.Client {
				o.BaseURL, o.Interval = fake.URL, time.Millisecond
				return slackapi.New(o)
			}
			require.NoError(t, os.MkdirAll(e.paths.ConfigDir, 0o700))
			require.NoError(t, os.WriteFile(filepath.Join(e.paths.ConfigDir, config.SmokeMarker), nil, 0o600))
			e.vars[config.EnvSmoke] = "1"
			e.vars[config.EnvConfigDir] = e.paths.ConfigDir
			e.vars[config.EnvSmokeXOXD] = fakeXOXD
			e.vars[config.EnvSmokeConsent] = "fixture-code"
			socketDir, err := os.MkdirTemp("", "sc")
			require.NoError(t, err)
			defer func() { _ = os.RemoveAll(socketDir) }()
			e.paths.Socket = filepath.Join(socketDir, "d")
			listener, err := net.Listen("unix", e.paths.Socket)
			require.NoError(t, err)
			var queries atomic.Int32
			server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				if r.URL.Path == wire.PathSyncStatus {
					queries.Add(1)
					assert.Equal(t, "acme-fixture", r.URL.Query().Get("login"))
					if status != http.StatusOK {
						w.WriteHeader(status)
						_, _ = w.Write([]byte(`{"error":{"class":"daemon","message":"fixture unavailable","next_step":"retry"}}`))
						return
					}
					_ = json.NewEncoder(w).Encode(wire.SyncStatus{Logins: []wire.SyncLogin{{Login: "acme-fixture", State: wire.SyncStarting}}})
					return
				}
				_ = json.NewEncoder(w).Encode(wire.Reload{Revision: 1})
			})}
			go func() { _ = server.Serve(listener) }()
			defer func() { _ = server.Close() }()
			result := e.run("auth", "login", "acme-fixture")
			require.Equal(t, 0, result.code, result.stderr)
			reg, err := e.manager.Load(t.Context())
			require.NoError(t, err)
			require.Len(t, reg.Logins, 1)
			assert.Equal(t, int32(1), queries.Load(), "readiness is a single snapshot, never a sync wait")
			assert.Contains(t, result.stdout, "Progress: slack-cli sync status --pretty")
			assert.NotContains(t, result.stdout, fakeXOXD)
			assert.NotContains(t, result.stdout, fakeXOXC)
		})
	}
}
