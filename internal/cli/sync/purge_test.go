package sync_test

import (
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// fakeDaemon answers reload and purge on e's socket; purge replies reply
// and records the consent code and login it was sent.
func fakeDaemon(t *testing.T, e *env, reply wire.SyncPurge) <-chan http.Header {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e.paths.Socket = filepath.Join(dir, "d.sock")
	ln, err := net.Listen("unix", e.paths.Socket)
	require.NoError(t, err)
	got := make(chan http.Header, 1)
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+wire.PathReload, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(wire.Reload{Revision: 2})
	})
	mux.HandleFunc("POST "+wire.PathSyncPurge, func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header.Clone()
		_ = json.NewEncoder(w).Encode(reply)
	})
	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return got
}

func TestPurgeConsentIsCheckedBeforeSettingsChange(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")

	for _, tc := range []struct {
		args  []string
		class string
		code  int
	}{
		{args: []string{"--purge"}, class: "consent", code: 4},
		{args: []string{"--purge", "--consent-code", "wrong"}, class: "consent", code: 4},
		{args: []string{"--consent-code", "code-acme"}, class: "usage", code: 2},
	} {
		r := e.run(append([]string{"sync", "enable", "--history-days", "365"}, tc.args...)...)
		f := r.failure(t)
		assert.Equal(t, tc.class, f["class"], tc.args)
		assert.Equal(t, tc.code, r.code, tc.args)
		assert.NotEmpty(t, f["next_step"], tc.args)
	}
	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.NotEqual(t, int64(365), reg.Find("acme").HistoryDays, "a refused purge saves no setting")

	for _, args := range [][]string{{"--purge"}, {"--consent-code", "code-acme"}} {
		f := e.run(append([]string{"sync", "disable"}, args...)...).failure(t)
		assert.Equal(t, "usage", f["class"], args)
	}
}

func TestPurgeWithoutDaemonKeepsTheSettings(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")

	r := e.run("sync", "enable", "--history-days", "365", "--purge", "--consent-code", "code-acme")
	f := r.failure(t)
	assert.Equal(t, "daemon", f["class"])
	assert.Contains(t, f["message"], "nothing was purged")
	reg, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	assert.Equal(t, int64(365), reg.Find("acme").HistoryDays)
}

func TestPurgeRunningReplyNamesSyncStatus(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	got := fakeDaemon(t, e, wire.SyncPurge{State: wire.PurgeRunning, NextStep: "run `slack-cli sync status`"})

	doc := e.run("sync", "enable", "--purge", "--consent-code", "code-acme", "--login", "acme").doc(t)
	assert.Equal(t, "sync_setting", doc["kind"])
	assert.Equal(t, true, doc["daemon"].(map[string]any)["reloaded"])
	purge := doc["purge"].(map[string]any)
	assert.Equal(t, "running", purge["state"])
	assert.Contains(t, purge["next_step"], "sync status")
	h := <-got
	assert.Equal(t, "code-acme", h.Get("X-Consent-Code"))
	assert.Equal(t, "acme", h.Get("X-Slack-CLI-Login"))

	doc = e.run("sync", "enable").doc(t)
	assert.NotContains(t, doc, "purge", "no --purge, no purge field")
}
