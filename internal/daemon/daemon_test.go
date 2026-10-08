package daemon

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

func socketEnv(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "d.sock")
	t.Setenv(config.EnvSocket, path)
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
