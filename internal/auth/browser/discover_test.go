package browser

import (
	"context"
	"runtime"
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

func TestHeadlessLinuxUsesManual(t *testing.T) {
	if runtime.GOOS != "linux" {
		return
	}
	t.Setenv("DISPLAY", "")
	t.Setenv("WAYLAND_DISPLAY", "")
	_, err := discover("")
	require.Error(t, err)
}

func TestCanceledBeforeLaunch(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := capture(ctx, captureOptions{})
	require.ErrorIs(t, err, context.Canceled)
}
