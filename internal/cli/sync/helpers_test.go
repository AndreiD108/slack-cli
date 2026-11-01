package sync_test

import (
	"bytes"
	"context"
	"crypto/rand"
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

var machineID = authreg.MachineID{Source: "linux-machine-id", Value: "cli-sync-test"}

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
	var stdout, stderr bytes.Buffer
	code := cli.Execute(e.t.Context(), cli.Options{Args: args, Stdout: &stdout, Stderr: &stderr, Deps: e.deps()})
	return result{code, stdout.String(), stderr.String()}
}

func (r result) doc(t *testing.T) map[string]any {
	t.Helper()
	require.Equal(t, 0, r.code, r.stderr)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &m), r.stdout)
	return m
}

func (r result) failure(t *testing.T) map[string]any {
	t.Helper()
	require.NotEqual(t, 0, r.code)
	require.Empty(t, r.stdout)
	var m struct {
		Error map[string]any `json:"error"`
	}
	require.NoError(t, json.Unmarshal([]byte(r.stderr), &m), r.stderr)
	return m.Error
}

// put stores a login with the given session.
func (e *env) put(name, team, user, xoxc, xoxd string) {
	e.t.Helper()
	v, err := authreg.NewConsentVerifier(rand.Reader, "code-"+name)
	require.NoError(e.t, err)
	_, err = e.manager.Put(e.t.Context(), authreg.NewLogin{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: user,
		XOXC: xoxc, XOXD: xoxd, Consent: v,
	})
	require.NoError(e.t, err)
}
