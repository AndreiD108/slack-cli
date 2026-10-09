package harness

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
)

func TestCheckWorkspaceAcceptsOnlyThePinnedHost(t *testing.T) {
	for _, arg := range []string{"smokeworkspace", "SmokeWorkspace.slack.com", "https://smokeworkspace.slack.com/"} {
		host, err := CheckWorkspace(arg)
		require.NoError(t, err, arg)
		assert.Equal(t, Workspace, host)
	}
	for _, arg := range []string{"", "acme", "acme.slack.com", "smokeworkspace.enterprise.slack.com", "smokeworkspace0"} {
		_, err := CheckWorkspace(arg)
		require.ErrorContains(t, err, "refusing to log in", arg)
	}
}

func TestSetupRefusesOtherWorkspaceBeforeAnything(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	t.Setenv(config.EnvSmokeXOXD, "xoxd-abc")
	t.Setenv(config.EnvSmokeConsent, "code")
	t.Setenv(EnvWorkspace, "acme.slack.com")

	h, err := setup(t.Context())
	require.ErrorContains(t, err, "refusing to log in")
	assert.Nil(t, h, "no run was started, so there is nothing to clean up")
	entries, err := os.ReadDir(tmp)
	require.NoError(t, err)
	assert.Empty(t, entries, "no run directory, build, daemon, or login")
}

func TestFailedDaemonLaunchKeepsCleanupWorking(t *testing.T) {
	dir := t.TempDir()
	h := &Harness{Roots: NewRoots(dir), bin: filepath.Join(dir, "missing-binary"), redact: NewRedactor()}
	h.suite.Add("remove run directory", func(context.Context) error { return os.RemoveAll(dir) })

	require.ErrorContains(t, h.launchDaemon(t.Context()), "start daemon")
	assert.Nil(t, h.daemon)
	var stderr bytes.Buffer
	assert.Equal(t, 0, h.finish(0, &stderr), "the only cleanup step succeeds")
	assert.NoDirExists(t, dir)
}

func TestFinishFailsPassingRunOnCleanupFailure(t *testing.T) {
	h := &Harness{redact: NewRedactor("code-77")}
	h.suite.Add("delete channel", func(context.Context) error { return errors.New("rejected code-77") })
	var stderr bytes.Buffer
	assert.Equal(t, 1, h.finish(0, &stderr))
	assert.Contains(t, stderr.String(), `cleanup "delete channel"`)
	assert.NotContains(t, stderr.String(), "code-77")

	h.suite.Add("delete channel", func(context.Context) error { return errors.New("again") })
	assert.Equal(t, 2, h.finish(2, &stderr), "a failing run keeps its own exit code")
}

func TestDescribeRedactsEachStreamBeforeComposing(t *testing.T) {
	const consent = `code"with\quote`
	h := &Harness{redact: NewRedactor("xoxd-abc", consent)}
	res := Result{
		Exit:   7,
		Stdout: []byte(`{"kind":"message","text":"private body","ts":"1.2"}` + "\n"),
		Stderr: []byte(`{"error":{"class":"consent","message":"code code\"with\\quote was wrong","next_step":"x"}}`),
	}
	got := h.describe(res, nil)
	assert.NotContains(t, got, "private body")
	assert.NotContains(t, got, "with", "JSON-escaped consent is redacted")
	assert.Contains(t, got, "[secret] was wrong")
	assert.Contains(t, got, `"ts":"1.2"`)
	assert.True(t, strings.HasPrefix(got, "exit 7; stderr: "))
}
