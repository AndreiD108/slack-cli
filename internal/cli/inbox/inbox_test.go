package inbox_test

import (
	"bytes"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/stretchr/testify/require"
)

func TestInvalidInputsBeforeDaemon(t *testing.T) {
	for _, args := range [][]string{
		{"read"},
		{"read", "x", "--limit", "0"},
		{"read", "x", "--limit", "1001"},
		{"read", "x", "--cursor", "x"},
		{"ack", "x"},
		{"ack", "x", "--cursor", ""},
		{"ack", "x", "--consent-code", "code"},
		{"create"},
		{"create", "bad name"},
		{"create", "x", "--since", "yesterday"},
		{"create", "x", "--since", "2026-01-01", "--cursor", "x"},
		{"create", "x", "--since", ""},
		{"reset", "x", "--cursor", ""},
		{"create", "x", "--event-type", ""},
		{"update", "x"},
		{"update", "x", "--event-type", "unknown"},
		{"get", "x", "--consent-code", "code"},
		{"delete", "x", "--attempt-id", "a"},
	} {
		t.Run(args[0]+"/"+joinArgs(args), func(t *testing.T) {
			var out, errout bytes.Buffer
			code := cli.Execute(t.Context(), cli.Options{Args: append([]string{"inbox"}, args...), Stdout: &out, Stderr: &errout, Deps: cli.Dependencies{Daemon: func() (*client.Client, error) { t.Fatal("invalid input reached daemon"); return nil, nil }}})
			require.Equal(t, 2, code, errout.String())
			require.Empty(t, out.String())
		})
	}
}

func joinArgs(args []string) string {
	var b bytes.Buffer
	for _, arg := range args {
		b.WriteString(arg)
		b.WriteByte(' ')
	}
	return b.String()
}

func TestManagementRequiresDaemon(t *testing.T) {
	for _, args := range [][]string{{"read", "x"}, {"ack", "x", "--cursor", "opaque"}, {"list"}, {"get", "x"}, {"create", "x"}, {"update", "x", "--event-type", "message_edited"}, {"reset", "x"}, {"delete", "x"}} {
		t.Run(args[0], func(t *testing.T) {
			var out, errout bytes.Buffer
			code := cli.Execute(t.Context(), cli.Options{Args: append([]string{"inbox"}, args...), Stdout: &out, Stderr: &errout, Deps: cli.Dependencies{Daemon: func() (*client.Client, error) { return client.New(t.TempDir() + "/absent.sock"), nil }}})
			require.Equal(t, 8, code, errout.String())
			require.Empty(t, out.String())
		})
	}
}
