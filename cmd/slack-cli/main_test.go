package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"testing"

	"github.com/spf13/cobra"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/cli"
)

const (
	reexecEnv    = "SLACK_CLI_TEST_REEXEC"
	violationEnv = "SLACK_CLI_TEST_VIOLATION"
)

// TestMain doubles as the sandboxed child: with reexecEnv set it installs
// the help sandbox, optionally commits a deliberate violation, then runs the
// real entrypoint.
func TestMain(m *testing.M) {
	if os.Getenv(reexecEnv) == "1" {
		if err := applyHelpSandbox(); err != nil {
			fmt.Fprintln(os.Stderr, "sandbox:", err)
			os.Exit(99)
		}
		if name := os.Getenv(violationEnv); name != "" {
			violations[name]()
			fmt.Fprintln(os.Stderr, "violation survived:", name)
			os.Exit(98)
		}
		os.Exit(run(os.Args[1:]))
	}
	os.Exit(m.Run())
}

func sandboxed(t *testing.T, violation string, args ...string) (stdout, stderr string, err error) {
	t.Helper()
	exe, exeErr := os.Executable()
	require.NoError(t, exeErr)
	home := t.TempDir()
	var out, errOut bytes.Buffer
	cmd := exec.CommandContext(context.Background(), exe, args...)
	cmd.Env = []string{
		reexecEnv + "=1", violationEnv + "=" + violation,
		"HOME=" + home, "XDG_CONFIG_HOME=" + home, "XDG_STATE_HOME=" + home,
		"XDG_CACHE_HOME=" + home, "XDG_DATA_HOME=" + home, "XDG_RUNTIME_DIR=" + home, "TMPDIR=" + home,
	}
	cmd.Dir = home
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err = cmd.Run()
	return out.String(), errOut.String(), err
}

func commandPaths() [][]string {
	root := cli.NewRoot(cli.Options{})
	var paths [][]string
	var walk func(cmd *cobra.Command, path []string)
	walk = func(cmd *cobra.Command, path []string) {
		paths = append(paths, path)
		for _, child := range cmd.Commands() {
			walk(child, append(append([]string{}, path...), child.Name()))
		}
	}
	walk(root, nil)
	return paths
}

// TestHelpRunsInsideSandbox runs the real process for every help path under
// a seccomp filter that kills it on any socket, exec, or filesystem change.
func TestHelpRunsInsideSandbox(t *testing.T) {
	for _, path := range commandPaths() {
		for _, flag := range []string{"--help", "-h"} {
			args := append(append([]string{}, path...), flag)
			stdout, stderr, err := sandboxed(t, "", args...)
			require.NoError(t, err, "%v: %s", args, stderr)
			assert.Contains(t, stdout, "Usage:", args)
			assert.Empty(t, stderr, args)
		}
	}
}

// TestSandboxKillsViolations proves the harness above would catch each kind
// of side effect rather than passing vacuously.
func TestSandboxKillsViolations(t *testing.T) {
	require.NotEmpty(t, violations)
	for name := range violations {
		t.Run(name, func(t *testing.T) {
			_, stderr, err := sandboxed(t, name, "--help")
			exitErr, ok := errors.AsType[*exec.ExitError](err)
			require.True(t, ok, "expected the process to be killed, got err=%v stderr=%s", err, stderr)
			status := exitErr.Sys().(syscall.WaitStatus)
			assert.True(t, status.Signaled() && status.Signal() == syscall.SIGSYS,
				"expected SIGSYS, got %v; stderr=%s", status, stderr)
		})
	}
}
