//go:build smoke_browser

package harness

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/creack/pty"
	"golang.org/x/term"
)

// GuidedLogin runs the real human ceremony on the isolated test workspace.
// This lane is opt-in because it needs a human at a terminal, not password automation.
func (h *Harness) GuidedLogin(ctx context.Context) error {
	if !term.IsTerminal(int(os.Stdin.Fd())) {
		return errors.New("unsupported environment: guided-browser smoke needs a human terminal")
	}
	if err := h.RequireTeam(ctx); err != nil {
		return err
	}
	profiles, err := os.MkdirTemp(h.Roots.Dir, "browser-profiles-")
	if err != nil {
		return errors.New("cannot prepare isolated browser profile root")
	}
	defer func() { _ = os.RemoveAll(profiles) }()
	cmd := exec.CommandContext(ctx, h.bin, "auth", "login", h.Workspace)
	h.browserEnvironment(cmd, profiles)
	transcript, runErr := runHumanCommand(cmd, os.Stdin, os.Stdout)
	entries, err := os.ReadDir(profiles)
	if err != nil || len(entries) != 0 {
		return errors.New("guided browser left an owned profile behind")
	}
	if runErr != nil {
		return errors.New("guided login did not complete; previous login must remain usable")
	}
	if strings.Contains(transcript, "d cookie value (input hidden):") {
		return errors.New("cookie entry does not verify guided acquisition; rerun this test and choose the browser option")
	}
	if containsSecret(transcript, h.redact) {
		return errors.New("guided login output contained a credential")
	}
	return h.RequireTeam(ctx)
}

func runHumanCommand(cmd *exec.Cmd, in *os.File, out io.Writer) (string, error) {
	state, err := term.GetState(int(in.Fd()))
	if err != nil {
		return "", err
	}
	defer func() { _ = term.Restore(int(in.Fd()), state) }()
	master, tty, err := pty.Open()
	if err != nil {
		return "", err
	}
	defer func() { _ = master.Close(); _ = tty.Close() }()
	if err := pty.InheritSize(in, tty); err != nil {
		return "", err
	}
	var transcript bytes.Buffer
	cmd.Stdin, cmd.Stdout, cmd.Stderr = in, tty, tty
	done := make(chan error, 1)
	go func() {
		_, err := io.Copy(io.MultiWriter(out, &transcript), master)
		done <- err
	}()
	runErr := cmd.Run()
	_ = tty.Close()
	copyErr := <-done
	if errors.Is(copyErr, syscall.EIO) {
		copyErr = nil
	}
	return transcript.String(), errors.Join(runErr, copyErr)
}

func (h *Harness) browserEnvironment(cmd *exec.Cmd, profiles string) {
	wayland := os.Getenv("WAYLAND_DISPLAY")
	if wayland != "" && !filepath.IsAbs(wayland) {
		wayland = filepath.Join(os.Getenv("XDG_RUNTIME_DIR"), wayland)
	}
	cmd.Env = h.Roots.Env("SLACK_CLI_SMOKE=0", "TMPDIR="+profiles,
		"DISPLAY="+os.Getenv("DISPLAY"), "WAYLAND_DISPLAY="+wayland,
		"XDG_SESSION_TYPE="+os.Getenv("XDG_SESSION_TYPE"), "XAUTHORITY="+os.Getenv("XAUTHORITY"),
		"TERM="+os.Getenv("TERM"), "COLORTERM="+os.Getenv("COLORTERM"), "NO_COLOR="+os.Getenv("NO_COLOR"))
}
