package harness

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestDeleteFileAlreadyGone(t *testing.T) {
	pinSynthetic(t)
	for _, code := range []string{"", "file_deleted", "file_not_found", "invalid_auth"} {
		t.Run(code, func(t *testing.T) {
			r := NewRoots(t.TempDir())
			require.NoError(t, os.MkdirAll(filepath.Dir(r.Socket), 0o700))
			bin := filepath.Join(r.Dir, "status")
			require.NoError(t, os.WriteFile(bin, []byte("#!/bin/sh\nprintf '%s\\n' '{\"team_id\":\""+TeamID+"\"}'\n"), 0o700))
			listener, err := net.Listen("unix", r.Socket)
			require.NoError(t, err)
			server := &http.Server{ReadHeaderTimeout: time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				assert.Equal(t, wire.PathSmokeCall, req.URL.Path)
				var call wire.SmokeCall
				if !assert.NoError(t, json.NewDecoder(req.Body).Decode(&call)) {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				assert.Equal(t, "files.delete", call.Method)
				assert.Equal(t, "F_SYNTHETIC", call.Params["file"])
				w.Header().Set("Content-Type", "application/json")
				if code == "" {
					_, _ = w.Write([]byte(`{"ok":true}`))
					return
				}
				w.WriteHeader(http.StatusBadGateway)
				_, _ = fmt.Fprintf(w, `{"error":{"class":"remote","message":"fixture failure","next_step":"inspect fixture","details":{"slack_code":"%s"}}}`, code)
			})}
			go func() { _ = server.Serve(listener) }()
			t.Cleanup(func() { _ = server.Close() })
			l := &Lane{Harness: &Harness{Roots: r, bin: bin, redact: NewRedactor()}}
			err = l.DeleteFile(t.Context(), "F_SYNTHETIC")
			if code == "" || code == "file_deleted" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
	}
}

func TestCheckWorkspaceAcceptsOnlyThePinnedHost(t *testing.T) {
	pinSynthetic(t)
	for _, arg := range []string{"sim-smoke", "SIM-Smoke.slack.com", "https://sim-smoke.slack.com/"} {
		host, err := CheckWorkspace(arg)
		require.NoError(t, err, arg)
		assert.Equal(t, Workspace, host)
	}
	for _, arg := range []string{"", "acme", "acme.slack.com", "sim-smoke.enterprise.slack.com", "sim-smoke0"} {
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
