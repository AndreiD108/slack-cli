package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/output"
)

type result struct {
	code   int
	stdout string
	stderr string
}

// run executes args against the production tree plus extra test commands.
func run(t *testing.T, deps Dependencies, args []string, extra ...*cobra.Command) result {
	t.Helper()
	return runCtx(t, context.Background(), deps, args, extra...)
}

func runCtx(t *testing.T, ctx context.Context, deps Dependencies, args []string, extra ...*cobra.Command) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	opts := Options{Args: args, Stdout: &stdout, Stderr: &stderr, Version: "1.2.3", Deps: deps}
	root := NewRoot(opts)
	root.AddCommand(extra...)
	code := executeRoot(ctx, root, opts)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func decodeError(t *testing.T, stderr string) map[string]any {
	t.Helper()
	var doc struct {
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(stderr), &doc), stderr)
	require.NotEmpty(t, doc.Error["next_step"], "next_step is mandatory")
	return doc.Error
}

func TestVersionDocument(t *testing.T) {
	r := run(t, denyAllDependencies(t), []string{"version"})
	require.Equal(t, 0, r.code)
	assert.Empty(t, r.stderr)
	assert.JSONEq(t,
		`{"schema":"slack-cli/v1","kind":"version","version":"1.2.3","go":"`+runtime.Version()+`"}`,
		r.stdout)
}

func TestUsageErrors(t *testing.T) {
	for name, args := range map[string][]string{
		"unknown command":    {"bogus"},
		"unknown flag":       {"version", "--bogus"},
		"extra argument":     {"version", "extra"},
		"bad format":         {"--format", "yaml", "version"},
		"prose unsupported":  {"version", "--format", "prose"},
		"consent on read":    {"version", "--consent-code", "x"},
		"full on a list":     {"conversations", "list", "--full"},
		"unknown in a group": {"grp", "bogus"},
	} {
		t.Run(name, func(t *testing.T) {
			r := run(t, denyAllDependencies(t), args, command.Group("grp", "test group", ""))
			assert.Equal(t, 2, r.code)
			assert.Empty(t, r.stdout)
			assert.Equal(t, "usage", decodeError(t, r.stderr)["class"])
		})
	}
}

func TestConsentCodeOnReadNamesTheFix(t *testing.T) {
	r := run(t, denyAllDependencies(t), []string{"version", "--consent-code", "x"})
	e := decodeError(t, r.stderr)
	assert.Contains(t, e["message"], "does not change Slack")
	assert.Equal(t, "rerun without --consent-code", e["next_step"])
}

func TestFullOnOtherCommandNamesTheReads(t *testing.T) {
	r := run(t, denyAllDependencies(t), []string{"search", "x", "--full"})
	e := decodeError(t, r.stderr)
	assert.Contains(t, e["message"], "messages history, messages get, and threads replies")
	assert.Equal(t, "rerun without --full", e["next_step"])
}

func TestMutationAcceptsConsentCode(t *testing.T) {
	cmd := &cobra.Command{Use: "mutate", Args: cobra.NoArgs}
	command.RequireConsent(cmd)
	var got string
	command.Finite(cmd, "mutated", func(cmd *cobra.Command, _ []string) (any, error) {
		got, _ = cmd.Flags().GetString(command.ConsentFlag)
		return nil, nil
	})
	r := run(t, denyAllDependencies(t), []string{"mutate", "--consent-code", "abc"}, cmd)
	require.Equal(t, 0, r.code, r.stderr)
	assert.Equal(t, "abc", got)
}

func TestFiniteFailureLeavesStdoutEmpty(t *testing.T) {
	cmd := &cobra.Command{Use: "fail"}
	command.Finite(cmd, "never", func(*cobra.Command, []string) (any, error) {
		return nil, failure.New(failure.NotFound, "no such message", "slack-cli messages list")
	})
	r := run(t, denyAllDependencies(t), []string{"fail"}, cmd)
	assert.Equal(t, 5, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "not_found", decodeError(t, r.stderr)["class"])
}

func TestUnencodableDetailsKeepClassAndExitCode(t *testing.T) {
	cmd := &cobra.Command{Use: "fail"}
	command.Finite(cmd, "never", func(*cobra.Command, []string) (any, error) {
		return nil, failure.New(failure.Remote, "slack rejected", "retry later").
			WithDetails(map[string]any{"bad": func() {}})
	})
	r := run(t, denyAllDependencies(t), []string{"fail"}, cmd)
	assert.Equal(t, 7, r.code)
	assert.Equal(t, "remote", decodeError(t, r.stderr)["class"])
}

func TestFiniteUnencodablePayloadIsInternalWithEmptyStdout(t *testing.T) {
	cmd := &cobra.Command{Use: "bad"}
	command.Finite(cmd, "bad", func(*cobra.Command, []string) (any, error) {
		return map[string]any{"kind": "clash"}, nil
	})
	r := run(t, denyAllDependencies(t), []string{"bad"}, cmd)
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "internal", decodeError(t, r.stderr)["class"])
}

func streamCmd(records int, err error) *cobra.Command {
	cmd := &cobra.Command{Use: "stream"}
	command.Stream(cmd, func(_ *cobra.Command, _ []string, w *output.StreamWriter) error {
		for i := range records {
			if werr := w.Write("tick", map[string]int{"n": i}); werr != nil {
				return werr
			}
		}
		return err
	})
	return cmd
}

func TestStreamFailureBeforeFirstRecord(t *testing.T) {
	r := run(t, denyAllDependencies(t), []string{"stream"},
		streamCmd(0, failure.New(failure.Daemon, "daemon not running", "start the slack-cli service")))
	assert.Equal(t, 8, r.code)
	assert.Empty(t, r.stdout)
	assert.Equal(t, "daemon", decodeError(t, r.stderr)["class"])
}

func TestStreamFailureAfterRecordsKeepsThemValid(t *testing.T) {
	r := run(t, denyAllDependencies(t), []string{"stream"},
		streamCmd(2, failure.New(failure.Remote, "websocket closed", "rerun the watch")))
	assert.Equal(t, 7, r.code)
	lines := strings.SplitAfter(r.stdout, "\n")
	assert.Equal(t, []string{`{"kind":"tick","n":0}` + "\n", `{"kind":"tick","n":1}` + "\n", ""}, lines)
	assert.Equal(t, "remote", decodeError(t, r.stderr)["class"])
}

func TestPlainErrorBecomesInternal(t *testing.T) {
	cmd := &cobra.Command{Use: "boom"}
	command.Finite(cmd, "never", func(*cobra.Command, []string) (any, error) {
		return nil, errors.New("boom")
	})
	r := run(t, denyAllDependencies(t), []string{"boom"}, cmd)
	assert.Equal(t, 1, r.code)
	assert.Equal(t, "internal", decodeError(t, r.stderr)["class"])
}

func TestPanicBecomesInternal(t *testing.T) {
	cmd := &cobra.Command{Use: "panic", Run: func(*cobra.Command, []string) { panic("kaboom") }}
	r := run(t, denyAllDependencies(t), []string{"panic"}, cmd)
	assert.Equal(t, 1, r.code)
	assert.Empty(t, r.stdout)
	e := decodeError(t, r.stderr)
	assert.Equal(t, "internal", e["class"])
	assert.Equal(t, "kaboom", e["details"].(map[string]any)["panic"])
}

func TestBareRootPrintsHelp(t *testing.T) {
	r := run(t, denyAllDependencies(t), nil)
	assert.Equal(t, 0, r.code)
	assert.Contains(t, r.stdout, "Output contract:")
	assert.Empty(t, r.stderr)
}

func TestDaemonRunsUntilCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	deps := Dependencies{RunDaemon: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		return nil
	}}
	done := make(chan result)
	go func() { done <- runCtx(t, ctx, deps, []string{"daemon"}) }()
	<-started
	cancel()
	select {
	case r := <-done:
		assert.Equal(t, 0, r.code)
		assert.Empty(t, r.stdout)
		assert.Empty(t, r.stderr)
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not stop after cancel")
	}
}

func TestDaemonFailureIsReported(t *testing.T) {
	deps := Dependencies{RunDaemon: func(context.Context) error {
		return failure.New(failure.Daemon, "socket in use", "stop the other slack-cli daemon")
	}}
	r := run(t, deps, []string{"daemon"})
	assert.Equal(t, 8, r.code)
	assert.Equal(t, "daemon", decodeError(t, r.stderr)["class"])
}
