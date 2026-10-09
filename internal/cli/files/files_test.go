package files_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFailuresBeforeTheDaemon(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1", "xoxc-a", "xoxd-a")
	file := filepath.Join(t.TempDir(), "a.txt")
	require.NoError(t, os.WriteFile(file, []byte("abc"), 0o600))
	blocks := filepath.Join(t.TempDir(), "blocks.json")
	require.NoError(t, os.WriteFile(blocks, []byte(`[{"type":"divider"}]`), 0o600))
	for _, tc := range []struct {
		args  []string
		class string
		text  string
	}{
		{args: []string{"files", "download", "F0123ABCD"}, class: "usage", text: "--out is required"},
		{args: []string{"files", "download", "F0123ABCD", "--out", "x", "--consent-code", "c"}, class: "usage"},
		{args: []string{"files", "download"}, class: "usage"},
		{args: []string{"files", "download", "F0123ABCD", "--out", "x"}, class: "daemon"},
		{args: []string{"messages", "send", "C1", "--file", file, "--blocks", blocks, "--consent-code", "c"}, class: "usage", text: "--blocks"},
		{args: []string{"messages", "reply", "C1", "1712345678.000100", "--file", file, "--broadcast", "--consent-code", "c"}, class: "usage", text: "--broadcast"},
		{args: []string{"messages", "send", "C1", "--file", "missing.txt", "--consent-code", "c"}, class: "daemon"},
		{args: []string{"messages", "send", "C1", "--text", "x", "--file-title", "t", "--consent-code", "c"}, class: "usage", text: "--file-title"},
		{args: []string{"messages", "send", "C1", "--file", file, "--file-title", "a", "--file-title", "b", "--consent-code", "c"}, class: "usage"},
		{args: []string{"messages", "send", "C1", "--file", file, "--consent-code", "c"}, class: "daemon"},
	} {
		name := strings.Join(tc.args, " ")
		f := e.run(tc.args...).failure(t)
		assert.Equal(t, tc.class, f["class"], name)
		if tc.text != "" {
			assert.Contains(t, f["message"], tc.text, name)
		}
	}
}

func TestHelpNamesTheFlow(t *testing.T) {
	e := newEnv(t)
	r := e.run("files", "download", "--help")
	require.Equal(t, 0, r.code)
	for _, want := range []string{"--out", "never replaced", "messages get", "class auth"} {
		assert.Contains(t, r.stdout, want)
	}
	r = e.run("messages", "send", "--help")
	require.Equal(t, 0, r.code)
	for _, want := range []string{"--file", "--file-title", "files download"} {
		assert.Contains(t, r.stdout, want)
	}
}
