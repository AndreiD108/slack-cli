package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func socketEnv(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "d.sock")
	t.Setenv(config.EnvSocket, path)
	// Never the developer's real registry or archive.
	t.Setenv(config.EnvConfigDir, filepath.Join(dir, "config"))
	t.Setenv(config.EnvDataDir, filepath.Join(dir, "data"))
	return path
}

func quietOptions() Options {
	return Options{Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func TestRunReturnsAfterCancelAndRemovesSocket(t *testing.T) {
	path := socketEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- Run(ctx, quietOptions()) }()
	require.Eventually(t, func() bool { _, err := os.Stat(path); return err == nil }, 5*time.Second, 10*time.Millisecond)
	cancel()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after cancel")
	}
	_, err := os.Stat(path)
	assert.ErrorIs(t, err, os.ErrNotExist)
}

func TestRunReportsBadSocketPath(t *testing.T) {
	t.Setenv(config.EnvSocket, "relative.sock")
	err := Run(context.Background(), quietOptions())
	assert.Equal(t, failure.Usage, failure.From(err).Class)
}

func TestSmokeRoutesOnlyUnderSmokeRoot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		marker bool
		want   failure.Class
	}{
		{"marker present", true, failure.Auth},
		{"marker absent", false, failure.Daemon},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := socketEnv(t)
			configDir := filepath.Join(t.TempDir(), "config")
			require.NoError(t, os.MkdirAll(configDir, 0o700))
			if tc.marker {
				require.NoError(t, os.WriteFile(filepath.Join(configDir, config.SmokeMarker), nil, 0o600))
			}
			t.Setenv(config.EnvConfigDir, configDir)
			t.Setenv(config.EnvDataDir, filepath.Join(t.TempDir(), "data"))
			t.Setenv(config.EnvSmoke, "1")

			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- Run(ctx, quietOptions()) }()
			t.Cleanup(func() {
				cancel()
				if err := <-done; err != nil {
					t.Log("daemon stopped:", err)
				}
			})
			require.Eventually(t, func() bool { _, err := os.Stat(path); return err == nil }, 5*time.Second, 10*time.Millisecond)

			err := client.New(path).Do(t.Context(), client.Call{Method: http.MethodPost, Path: wire.PathSmokeFeedDrop}, nil)
			assert.Equal(t, tc.want, failure.From(err).Class, "an empty smoke registry answers auth; an unregistered route answers daemon")
		})
	}
}
