package content_test

import (
	"bufio"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestWriteFailuresBeforeTheDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	for _, tc := range []struct {
		args  []string
		class string
		step  string
	}{
		{args: []string{"attempts", "get", "attempt-1", "--consent-code", "x"}, class: "usage"},
		{args: []string{"messages", "send", "C1", "--blocks", "missing.json", "--consent-code", "x"}, class: "usage", step: "readable file"},
		{args: []string{"reactions", "add", "C1", "1712345678.000100", "--consent-code", "x"}, class: "usage"},
		{args: []string{"conversations", "open", "--consent-code", "x"}, class: "usage"},
		{args: []string{"messages", "send", "C1", "--text", "hi", "--consent-code", "x"}, class: "daemon"},
		{args: []string{"attempts", "get", "attempt-1"}, class: "daemon"},
	} {
		name := strings.Join(tc.args, " ")
		f := e.run(tc.args...).failure(t)
		assert.Equal(t, tc.class, f["class"], name)
		if tc.step != "" {
			assert.Contains(t, f["next_step"], tc.step, name)
		}
		if details, ok := f["details"].(map[string]any); ok {
			assert.NotContains(t, details, wire.DetailAttemptID, "nothing reached the daemon: %s", name)
		}
	}
}

func TestBlocksMustBeANonEmptyArray(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	path := filepath.Join(t.TempDir(), "blocks.json")
	require.NoError(t, os.WriteFile(path, []byte(`{"type":"section"}`), 0o600))
	f := e.run("messages", "send", "C1", "--blocks", path, "--consent-code", "x").failure(t)
	assert.Equal(t, "usage", f["class"])
	assert.Contains(t, f["next_step"], "JSON array")
}

// dropAfterRead serves the socket by reading one request and closing the
// connection unanswered; it reports the request.
func dropAfterRead(t *testing.T, socket string) <-chan *http.Request {
	t.Helper()
	ln, err := net.Listen("unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan *http.Request, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		req, err := http.ReadRequest(bufio.NewReader(conn))
		if err == nil {
			got <- req
		}
	}()
	return got
}

func TestWriteWithoutAnAnswerNamesTheAttempt(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	e.paths.Socket = filepath.Join(dir, "d.sock")
	got := dropAfterRead(t, e.paths.Socket)

	r := e.run("messages", "send", "#general", "--text", "hi", "--consent-code", "code-acme", "--attempt-id", "attempt-cli-1")
	f := r.failure(t)
	assert.Equal(t, "daemon", f["class"])
	assert.Equal(t, 8, r.code)
	details, _ := f["details"].(map[string]any)
	assert.Equal(t, "attempt-cli-1", details[wire.DetailAttemptID])
	assert.Equal(t, "unknown", details[wire.DetailAttemptState])
	assert.Contains(t, f["next_step"], "do not rerun")
	assert.Contains(t, f["next_step"], "slack-cli attempts get attempt-cli-1")

	req := <-got
	assert.Equal(t, wire.PathMessageSend, req.URL.Path)
	assert.Equal(t, "code-acme", req.Header.Get(consent.Header))
	var body wire.MessageSendRequest
	require.NoError(t, json.NewDecoder(req.Body).Decode(&body))
	assert.Equal(t, wire.MessageSendRequest{AttemptID: "attempt-cli-1", Conversation: "#general", Text: "hi"}, body)
}

func TestWriteHelpExplainsConsentAndAttempts(t *testing.T) {
	e := newEnv(t)
	for _, args := range []string{"messages send --help", "reactions add --help", "conversations join --help"} {
		r := e.run(strings.Fields(args)...)
		assert.Equal(t, 0, r.code, args)
		for _, w := range []string{"--consent-code", "--attempt-id", "uncertain", "attempts get"} {
			assert.Contains(t, r.stdout, w, args)
		}
	}
}
