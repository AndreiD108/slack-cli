package browser

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMissingBrowser(t *testing.T) {
	t.Setenv("DISPLAY", ":99")
	_, err := discover("/not-installed/browser-secret")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "browser-secret")
}

func TestHeadlessLinuxRefusesGuided(t *testing.T) {
	if runtime.GOOS != "linux" {
		return
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	_, err := discover("")
	require.Error(t, err)
}

func TestBrowserCommandOwnsTemporaryPaths(t *testing.T) {
	root := t.TempDir()
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(root, alias))
	t.Chdir(root)
	t.Setenv("TMPDIR", "/external/temp")
	canonical, err := os.Getwd()
	require.NoError(t, err)
	cmd, err := browserCommand(t.Context(), "./fixture-browser", filepath.Join(alias, "profile"), interactiveArgs("profile", "about:blank"))
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(canonical, "fixture-browser"), cmd.Path)
	resolvedRoot, err := filepath.EvalSymlinks(root)
	require.NoError(t, err)
	assert.Equal(t, resolvedRoot, cmd.Dir)
	env := map[string]string{}
	for _, item := range cmd.Env {
		key, value, _ := strings.Cut(item, "=")
		env[key] = value
	}
	assert.Equal(t, ".", env["TMPDIR"])
	assert.Equal(t, "/external/temp", os.Getenv("TMPDIR"))
	assert.Contains(t, cmd.Args, "--user-data-dir=profile")
}

func TestCanceledBeforeLaunch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := capture(ctx, captureOptions{})
	require.ErrorIs(t, err, context.Canceled)
}
