package search_test

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
)

// run executes the CLI with no daemon listening and returns the exit code
// and the stderr error class.
func run(t *testing.T, args ...string) (int, string) {
	t.Helper()
	sock := filepath.Join(t.TempDir(), "absent.sock")
	var stdout, stderr bytes.Buffer
	code := cli.Execute(t.Context(), cli.Options{Args: args, Stdout: &stdout, Stderr: &stderr, Deps: cli.Dependencies{
		Daemon: func() (*client.Client, error) { return client.New(sock), nil },
	}})
	require.Empty(t, stdout.String())
	var m struct {
		Error struct {
			Class string `json:"class"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(stderr.Bytes(), &m), stderr.String())
	return code, m.Error.Class
}

func TestSearchUsage(t *testing.T) {
	cases := map[string][]string{
		"no words":                 {"search"},
		"blank words":              {"search", "  "},
		"zero limit":               {"search", "x", "--limit", "0"},
		"bad since":                {"search", "x", "--since", "yesterday"},
		"bad until":                {"search", "x", "--until", "2026-13-01"},
		"unknown flag":             {"search", "x", "--nope"},
		"monitoring with unjoined": {"search", "x", "--monitoring", "--include-unjoined"},
		"unknown mode":             {"search", "x", "--mode", "exact"},
		"unknown sort":             {"search", "x", "--sort", "recent"},
		"empty sort":               {"search", "x", "--sort", ""},
		"empty mode":               {"search", "x", "--mode", ""},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			code, class := run(t, args...)
			assert.Equal(t, 2, code)
			assert.Equal(t, "usage", class)
		})
	}
}

func TestSearchReachesDaemon(t *testing.T) {
	for name, args := range map[string][]string{
		"newest":         {"search", "x", "--sort", "newest"},
		"oldest":         {"search", "x", "--sort", "oldest"},
		"relevance":      {"search", "x", "--sort", "relevance"},
		"words joined":   {"search", "deploy", "failed"},
		"every filter":   {"search", "x", "--channel", "#general", "--dm", "Doe, Jane", "--user", "U1", "--kind", "dm,group_dm", "--since", "2026-10-01", "--until", "1791158400", "--include-unjoined", "--limit", "500"},
		"prose accepted": {"--format", "prose", "search", "x"},
		"monitoring":     {"search", "x", "--monitoring", "--channel", "#alerts"},
		"keyword all":    {"search", "x", "y", "--mode", "keyword", "--all"},
		"semantic":       {"search", "x", "--mode", "semantic"},
		"hybrid":         {"search", "x", "--mode", "hybrid", "--all"},
	} {
		t.Run(name, func(t *testing.T) {
			code, class := run(t, args...)
			assert.Equal(t, 8, code, "valid arguments reach the (absent) daemon")
			assert.Equal(t, "daemon", class)
		})
	}
}

func TestSearchHelpNamesModes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := cli.Execute(t.Context(), cli.Options{Args: []string{"search", "--help"}, Stdout: &stdout, Stderr: &stderr})
	require.Equal(t, 0, code, stderr.String())
	for _, want := range []string{"--mode hybrid", "--mode keyword", "--mode semantic", "--all"} {
		assert.Contains(t, stdout.String(), want)
	}
}
