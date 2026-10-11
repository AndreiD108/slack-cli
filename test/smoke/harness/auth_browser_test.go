//go:build smoke_browser

package harness

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	cliauth "github.com/AndreiD108/slack-cli/internal/cli/auth"
	"github.com/creack/pty"
	"golang.org/x/term"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHumanCommandCapturesTerminalOutputAndRestoresInput(t *testing.T) {
	for _, code := range []int{0, 7} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			master, tty, err := pty.Open()
			require.NoError(t, err)
			t.Cleanup(func() { _ = master.Close(); _ = tty.Close() })
			saved, err := term.GetState(int(tty.Fd()))
			require.NoError(t, err)
			cmd := exec.CommandContext(t.Context(), "sh", "-c", fmt.Sprintf("test -t 0 && test -t 1 && test -t 2 || exit 99; stty -echo; printf fixture-out; printf fixture-err >&2; exit %d", code))
			var out bytes.Buffer
			transcript, err := runHumanCommand(cmd, tty, &out)
			if code == 0 {
				require.NoError(t, err)
			} else {
				var exited *exec.ExitError
				require.ErrorAs(t, err, &exited)
				assert.Equal(t, code, exited.ExitCode())
			}
			assert.Equal(t, "fixture-outfixture-err", transcript)
			assert.Equal(t, transcript, out.String())
			restored, err := term.GetState(int(tty.Fd()))
			require.NoError(t, err)
			assert.Equal(t, saved, restored)
		})
	}
}

func TestHumanCommandSelector(t *testing.T) {
	if mode := os.Getenv("SLACK_CLI_TEST_SELECTOR_CHILD"); mode != "" {
		p, err := cliauth.NewTerminal(os.Stdin, os.Stderr)
		require.NoError(t, err)
		selected, err := p.Select(t.Context(), "Fixture selection", "", []string{"First", "Second"})
		if mode == "cancel" {
			require.ErrorIs(t, err, context.Canceled)
			return
		}
		require.NoError(t, err)
		require.Equal(t, 1, selected)
		require.NoError(t, os.WriteFile(os.Getenv("SLACK_CLI_TEST_SELECTOR_READY"), nil, 0o600))
		line, err := p.Line(t.Context(), "Fixture line: ")
		require.NoError(t, err)
		require.Equal(t, "after-selection", line)
		return
	}
	for _, mode := range []string{"submit", "cancel"} {
		t.Run(mode, func(t *testing.T) {
			master, tty, err := pty.Open()
			require.NoError(t, err)
			t.Cleanup(func() { _ = master.Close(); _ = tty.Close() })
			require.NoError(t, pty.Setsize(tty, &pty.Winsize{Rows: 24, Cols: 100}))
			go func() { _, _ = io.Copy(io.Discard, master) }()
			saved, err := term.GetState(int(tty.Fd()))
			require.NoError(t, err)
			binary, err := os.Executable()
			require.NoError(t, err)
			ready := filepath.Join(t.TempDir(), "ready")
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, binary, "-test.run=^TestHumanCommandSelector$")
			cmd.Env = append(os.Environ(), "TERM=xterm-256color", "SLACK_CLI_TEST_SELECTOR_CHILD="+mode, "SLACK_CLI_TEST_SELECTOR_READY="+ready)
			type result struct {
				transcript string
				err        error
			}
			done := make(chan result, 1)
			go func() {
				transcript, err := runHumanCommand(cmd, tty, io.Discard)
				done <- result{transcript, err}
			}()
			require.Eventually(t, func() bool {
				state, err := term.GetState(int(tty.Fd()))
				return err == nil && !reflect.DeepEqual(saved, state)
			}, 2*time.Second, time.Millisecond)
			keys := "\x03"
			if mode == "submit" {
				keys = "\x1b[B\r"
			}
			_, err = master.WriteString(keys)
			require.NoError(t, err)
			if mode == "submit" {
				require.Eventually(t, func() bool { _, err := os.Stat(ready); return err == nil }, 2*time.Second, time.Millisecond)
				_, err = master.WriteString("after-selection\r")
				require.NoError(t, err)
			}
			got := <-done
			require.NoError(t, got.err, got.transcript)
			restored, err := term.GetState(int(tty.Fd()))
			require.NoError(t, err)
			assert.Equal(t, saved, restored)
		})
	}
}

func TestBrowserEnvironmentKeepsIsolationAndDisplay(t *testing.T) {
	root := t.TempDir()
	profiles := filepath.Join(root, "profiles")
	require.NoError(t, os.Mkdir(profiles, 0o700))
	alias := filepath.Join(root, "alias")
	require.NoError(t, os.Symlink(profiles, alias))
	h := &Harness{Roots: NewRoots(root)}
	t.Setenv("XDG_RUNTIME_DIR", "/run/user/1234")
	for _, display := range []string{"wayland-0", "/run/custom/display", ""} {
		t.Run(display, func(t *testing.T) {
			t.Setenv("WAYLAND_DISPLAY", display)
			cmd := exec.CommandContext(t.Context(), "/unused")
			h.browserEnvironment(cmd, alias)
			assert.Empty(t, cmd.Dir)
			assert.Contains(t, cmd.Env, "TMPDIR="+alias)
			want := display
			if display == "wayland-0" {
				want = "/run/user/1234/wayland-0"
			}
			assert.Contains(t, cmd.Env, "WAYLAND_DISPLAY="+want)
			assert.Contains(t, cmd.Env, "XDG_RUNTIME_DIR="+filepath.Join(h.Roots.Home, "xdg-runtime"))
			assert.Contains(t, cmd.Env, "SLACK_CLI_CONFIG_DIR="+h.Roots.Config)
			assert.Contains(t, cmd.Env, "SLACK_CLI_DATA_DIR="+h.Roots.Data)
			assert.Contains(t, cmd.Env, "SLACK_CLI_SOCKET="+h.Roots.Socket)
		})
	}
}
