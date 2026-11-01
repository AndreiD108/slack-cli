package auth_test

import (
	"bytes"
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	cliauth "github.com/AndreiD108/slack-cli/internal/cli/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

func TestSelectKeysAndTerminalRestoration(t *testing.T) {
	for _, tc := range []struct {
		name, keys string
		want       int
		canceled   bool
	}{
		{"default", "\r", 0, false},
		{"down", "\x1b[B\r", 1, false},
		{"up", "\x1b[B\x1b[A\r", 0, false},
		{"cancel", "\x03", 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("TERM", "xterm-256color")
			controller, tty := openPTY(t)
			require.NoError(t, unix.IoctlSetWinsize(int(tty.Fd()), unix.TIOCSWINSZ, &unix.Winsize{Row: 24, Col: 100}))
			saved, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
			require.NoError(t, err)
			p, err := cliauth.NewTerminal("slack-cli auth login acme", tty, tty)
			require.NoError(t, err)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			type result struct {
				selected int
				err      error
			}
			done := make(chan result, 1)
			go func() {
				selected, err := p.Select(ctx, "Sign in", "Choose a method", []string{"Browser", "Cookie"})
				done <- result{selected, err}
			}()
			require.Eventually(t, func() bool { return !echoOn(t, tty) }, time.Second, time.Millisecond)
			_, err = controller.WriteString(tc.keys)
			require.NoError(t, err)
			got := <-done
			if tc.canceled {
				require.ErrorIs(t, got.err, context.Canceled)
			} else {
				require.NoError(t, got.err)
				assert.Equal(t, tc.want, got.selected)
			}
			restored, err := unix.IoctlGetTermios(int(tty.Fd()), unix.TCGETS)
			require.NoError(t, err)
			assert.Equal(t, saved, restored)
		})
	}
}

func TestSelectContextCancellationRestoresTerminal(t *testing.T) {
	t.Setenv("TERM", "xterm-256color")
	_, tty := openPTY(t)
	p, err := cliauth.NewTerminal("slack-cli auth login acme", tty, tty)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	_, err = p.Select(ctx, "Sign in", "", []string{"Browser", "Cookie"})
	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.True(t, echoOn(t, tty))
}

func TestSelectRefusesRedirectedOutputWithoutTerminalEscapes(t *testing.T) {
	_, tty := openPTY(t)
	var out bytes.Buffer
	p, err := cliauth.NewTerminal("slack-cli auth login acme", tty, &out)
	require.NoError(t, err)
	_, err = p.Select(t.Context(), "Sign in", "", []string{"Browser", "Cookie"})
	require.Error(t, err)
	assert.Equal(t, failure.Usage, failure.From(err).Class)
	assert.Empty(t, out.String())
	assert.True(t, echoOn(t, tty))
}
