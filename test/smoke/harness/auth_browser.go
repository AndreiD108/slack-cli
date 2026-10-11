//go:build smoke_browser

package harness

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"strings"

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
	cmd.Env = h.Roots.Env("SLACK_CLI_SMOKE=0", "TMPDIR="+profiles,
		"DISPLAY="+os.Getenv("DISPLAY"), "WAYLAND_DISPLAY="+os.Getenv("WAYLAND_DISPLAY"),
		"XDG_SESSION_TYPE="+os.Getenv("XDG_SESSION_TYPE"), "XAUTHORITY="+os.Getenv("XAUTHORITY"))
	var transcript bytes.Buffer
	cmd.Stdin = os.Stdin
	cmd.Stdout = io.MultiWriter(os.Stdout, &transcript)
	cmd.Stderr = io.MultiWriter(os.Stderr, &transcript)
	runErr := cmd.Run()
	entries, err := os.ReadDir(profiles)
	if err != nil || len(entries) != 0 {
		return errors.New("guided browser left an owned profile behind")
	}
	if runErr != nil {
		return errors.New("guided login did not complete; previous login must remain usable")
	}
	if strings.Contains(transcript.String(), "Guided login unavailable:") || strings.Contains(transcript.String(), "d cookie value (input hidden):") {
		return errors.New("unsupported browser or SSO environment: manual fallback does not verify guided acquisition")
	}
	if containsSecret(transcript.String(), h.redact) {
		return errors.New("guided login output contained a credential")
	}
	return h.RequireTeam(ctx)
}
