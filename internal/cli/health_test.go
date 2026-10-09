package cli

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestHealthDocument(t *testing.T) {
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	socket := filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, wire.PathHealth, r.URL.Path)
		w.Header().Set("Content-Type", wire.ContentTypeJSON)
		_, _ = w.Write([]byte(`{"version":"v9","protocol":13,"started_at":"2026-10-09T00:00:00Z","uptime_seconds":5,"vector":{"state":"off"}}`))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	deps := Dependencies{Daemon: func() (*client.Client, error) { return client.New(socket), nil }}
	r := run(t, deps, []string{"health"})
	require.Equal(t, 0, r.code, r.stderr)
	var doc map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &doc))
	assert.Equal(t, "health", doc["kind"])
	assert.Equal(t, "v9", doc["version"])
	assert.InDelta(t, 13, doc["protocol"], 0)
}

func TestHealthWithoutDaemonIsDaemonClass(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "absent.sock")
	deps := Dependencies{Daemon: func() (*client.Client, error) { return client.New(socket), nil }}
	r := run(t, deps, []string{"health"})
	assert.Equal(t, 8, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "daemon", decodeError(t, r.stderr)["class"])
}
