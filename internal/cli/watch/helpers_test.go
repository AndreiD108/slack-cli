package watch_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

type testMachine struct{}

var machineID = authreg.MachineID{Source: "linux-machine-id", Value: "cli-watch-test"}

func (testMachine) Preferred(context.Context) (authreg.MachineID, error) { return machineID, nil }

func (testMachine) Pinned(context.Context, string) (authreg.MachineID, error) { return machineID, nil }

// env is one CLI process environment over a temp configuration root.
type env struct {
	t       *testing.T
	paths   config.Paths
	manager *authreg.Manager
}

func newEnv(t *testing.T) *env {
	t.Helper()
	dir := t.TempDir()
	paths := config.Paths{
		Socket:    filepath.Join(dir, "absent.sock"),
		DataDir:   filepath.Join(dir, "data"),
		ConfigDir: filepath.Join(dir, "conf"),
	}
	return &env{
		t: t, paths: paths,
		manager: authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: paths.ConfigDir, Machines: testMachine{}})),
	}
}

func (e *env) deps() cli.Dependencies {
	return cli.Dependencies{
		RunDaemon: func(context.Context) error { return errors.New("no daemon in tests") },
		Paths:     func() (config.Paths, error) { return e.paths, nil },
		Getenv:    func(string) string { return "" },
		Registry:  func() (*authreg.Manager, error) { return e.manager, nil },
		Daemon:    func() (*client.Client, error) { return client.New(e.paths.Socket), nil },
		Terminal: func(string) (ceremony.Prompter, error) {
			return nil, failure.New(failure.Usage, "no terminal in tests", "use a preset")
		},
		SlackClient: func(slackapi.Options) *slackapi.Client {
			e.t.Error("unexpected Slack client")
			return nil
		},
	}
}

type result struct {
	code   int
	stdout string
	stderr string
}

func (e *env) run(args ...string) result {
	e.t.Helper()
	return e.runCtx(e.t.Context(), args...)
}

func (e *env) runCtx(ctx context.Context, args ...string) result {
	var stdout, stderr bytes.Buffer
	code := cli.Execute(ctx, cli.Options{Args: args, Stdout: &stdout, Stderr: &stderr, Deps: e.deps()})
	return result{code, stdout.String(), stderr.String()}
}

// failure decodes the stderr error line of a failed run.
func (r result) failure(t *testing.T) map[string]any {
	t.Helper()
	require.NotEqual(t, 0, r.code)
	var m struct {
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.stderr), &m), r.stderr)
	require.NotEmpty(t, m.Error["next_step"])
	return m.Error
}
