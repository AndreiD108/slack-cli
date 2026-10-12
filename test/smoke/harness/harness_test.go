package harness

import (
	"context"
	"errors"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
)

func TestStackRunsNewestFirstAndKeepsGoing(t *testing.T) {
	var s Stack
	var order []string
	add := func(name string, err error) {
		s.Add(name, func(context.Context) error { order = append(order, name); return err })
	}
	add("channel", nil)
	add("message", errors.New("boom"))
	s.Add("upload", func(context.Context) error { order = append(order, "upload"); panic("bad") })
	add("reaction", nil)

	failures := s.Run(t.Context())
	assert.Equal(t, []string{"reaction", "upload", "message", "channel"}, order)
	require.Len(t, failures, 2)
	require.ErrorContains(t, failures[0], `cleanup "upload": panic: bad`)
	require.ErrorContains(t, failures[1], `cleanup "message": boom`)
	assert.Empty(t, s.Run(t.Context()), "a run empties the stack")
}

func TestRedactorScrubsSecretsTokensURLsAndBodies(t *testing.T) {
	const xoxd = "xoxd-Secret/Value+With=="
	r := NewRedactor(xoxd, "consent-123", "")
	in := strings.Join([]string{
		"cookie " + xoxd + " and " + url.QueryEscape(xoxd),
		"code consent-123",
		"token xoxc-1111-2222 header Cookie: d=abc",
		"socket wss://wss-primary.slack.com/link/?ticket=abc",
		`{"kind":"message","text":"hello world","nested":[{"blocks":[1],"files":[{"content":"bytes"}]}],"id":"C1"}`,
	}, "\n")
	out := r.String(in)
	for _, leaked := range []string{"Secret/Value", url.QueryEscape(xoxd), "consent-123", "xoxc-1111", "d=abc", "ticket", "hello world", "bytes"} {
		assert.NotContains(t, out, leaked)
	}
	assert.Contains(t, out, `"id":"C1"`, "non-body JSON fields stay readable")
	assert.Contains(t, out, `"kind":"message"`)
}

// pinSynthetic swaps the committed pins for a synthetic workspace and team.
func pinSynthetic(t *testing.T) {
	t.Helper()
	pins, host, team := [2]string{workspacePin, teamPin}, Workspace, TeamID
	Workspace, TeamID = "sim-smoke.slack.com", "T0SIMSMOKE1"
	workspacePin, teamPin = digest(Workspace), digest(TeamID)
	t.Cleanup(func() { workspacePin, teamPin, Workspace, TeamID = pins[0], pins[1], host, team })
}

func TestCheckTeamAcceptsOnlyThePinnedTeam(t *testing.T) {
	pinSynthetic(t)
	require.NoError(t, CheckTeam(TeamID))
	for _, observed := range []string{"", "T0000000001", strings.ToLower(TeamID)} {
		err := CheckTeam(observed)
		require.Error(t, err, observed)
		assert.ErrorContains(t, err, "refusing to act")
	}
}

func TestRootsEnvInheritsNothing(t *testing.T) {
	t.Setenv(config.EnvDataDir, "/home/someone/.local/share/slack-cli")
	t.Setenv("XDG_CONFIG_HOME", "/home/someone/.config")
	r := NewRoots(t.TempDir())
	env := r.Env("EXTRA=1")
	for _, kv := range env {
		name, value, _ := strings.Cut(kv, "=")
		assert.NotContains(t, value, "/home/someone", name)
		if name != "PATH" && name != config.EnvSmoke && name != "EXTRA" {
			assert.True(t, r.Contains(value), "%s=%s lies outside the run directory", name, value)
		}
	}
	assert.Contains(t, env, config.EnvSmoke+"=1")
	assert.Contains(t, env, "EXTRA=1")
}

func TestRootsContains(t *testing.T) {
	r := NewRoots("/tmp/run")
	assert.True(t, r.Contains("/tmp/run/config"))
	assert.True(t, r.Contains(r.Socket))
	assert.False(t, r.Contains("/tmp/run-other/config"))
	assert.False(t, r.Contains("/tmp"))
	assert.False(t, r.Contains(""))
	assert.False(t, r.Contains(filepath.Join(r.Dir, "..", "x")))
}

func TestContainsSecret(t *testing.T) {
	r := NewRedactor("xoxd-abc", "code-9")
	assert.True(t, containsSecret("level=INFO msg=x d=xoxd-abc", r))
	assert.True(t, containsSecret("code-9", r))
	assert.True(t, containsSecret("token xoxc-1-2", r))
	assert.False(t, containsSecret("level=INFO msg=\"daemon listening\"", r))
}

func TestRunIDNames(t *testing.T) {
	now := time.Date(2026, 10, 9, 12, 30, 0, 0, time.UTC)
	a, b := NewRunID(now), NewRunID(now)
	assert.NotEqual(t, a, b, "random suffix separates runs started the same second")
	assert.True(t, strings.HasPrefix(a.Name("channel"), "smoke-20261009-123000-"))
	assert.True(t, strings.HasSuffix(a.Name("channel"), "-channel"))
}
