package auth_test

import (
	"context"
	"fmt"
	"io"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	cliauth "github.com/AndreiD108/slack-cli/internal/cli/auth"
)

// openPTY returns the controlling and terminal ends of a new pseudo-terminal.
func openPTY(t *testing.T) (controller, tty *os.File) {
	t.Helper()
	controller, err := os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = controller.Close() })
	require.NoError(t, unix.IoctlSetPointerInt(int(controller.Fd()), unix.TIOCSPTLCK, 0))
	n, err := unix.IoctlGetInt(int(controller.Fd()), unix.TIOCGPTN)
	require.NoError(t, err)
	tty, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", n), os.O_RDWR|unix.O_NOCTTY, 0)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tty.Close() })
	// Drain the controller so prompts never fill the pty buffer.
	go func() { _, _ = io.Copy(io.Discard, controller) }()
	return controller, tty
}

func echoOn(t *testing.T, tty *os.File) bool {
	t.Helper()
	tio, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
	require.NoError(t, err)
	return tio.Lflag&unix.ECHO != 0
}

func TestSecretReadsLineAndRestoresEcho(t *testing.T) {
	controller, tty := openPTY(t)
	p, err := cliauth.NewTerminal("slack-cli auth login acme", tty, io.Discard)
	require.NoError(t, err)
	require.True(t, echoOn(t, tty))

	go func() {
		time.Sleep(20 * time.Millisecond)
		_, _ = controller.WriteString("xoxd-secret\r")
	}()
	got, err := p.Secret(t.Context(), "cookie: ")
	require.NoError(t, err)
	assert.Equal(t, "xoxd-secret", got)
	assert.True(t, echoOn(t, tty))
}

func TestSecretCancelRestoresEcho(t *testing.T) {
	_, tty := openPTY(t)
	p, err := cliauth.NewTerminal("slack-cli auth login acme", tty, io.Discard)
	require.NoError(t, err)

	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	_, err = p.Secret(canceled, "cookie: ")
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, echoOn(t, tty), "canceled before the read")

	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	_, err = p.Secret(ctx, "cookie: ")
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.True(t, echoOn(t, tty), "canceled during the read")
}
