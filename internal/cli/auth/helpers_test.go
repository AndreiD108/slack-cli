package auth_test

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
	cliauth "github.com/AndreiD108/slack-cli/internal/cli/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

type testMachine struct{}

var machineID = authreg.MachineID{Source: "linux-machine-id", Value: "cli-auth-test"}

func (testMachine) Preferred(context.Context) (authreg.MachineID, error) { return machineID, nil }

func (testMachine) Pinned(context.Context, string) (authreg.MachineID, error) { return machineID, nil }

// env is one CLI process environment over a temp configuration root.
type env struct {
	t        *testing.T
	paths    config.Paths
	manager  *authreg.Manager
	vars     map[string]string
	terminal func() (ceremony.Prompter, error)
	slack    func(slackapi.Options) *slackapi.Client
}

func newEnv(t *testing.T) *env {
	t.Helper()
	*cliauth.ConsentFailureDelay = 0
	dir := t.TempDir()
	paths := config.Paths{
		Socket:    filepath.Join(dir, "absent.sock"),
		DataDir:   filepath.Join(dir, "data"),
		ConfigDir: filepath.Join(dir, "conf"),
	}
	return &env{
		t:       t,
		paths:   paths,
		manager: authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: paths.ConfigDir, Machines: testMachine{}})),
		vars:    map[string]string{},
		terminal: func() (ceremony.Prompter, error) {
			return nil, failure.New(failure.Usage, "no terminal in tests", "use a preset")
		},
		slack: func(slackapi.Options) *slackapi.Client {
			t.Error("unexpected Slack client")
			return nil
		},
	}
}

func (e *env) deps() cli.Dependencies {
	return cli.Dependencies{
		RunDaemon: func(context.Context) error { return errors.New("no daemon in tests") },
		Paths:     func() (config.Paths, error) { return e.paths, nil },
		Getenv:    func(k string) string { return e.vars[k] },
		Registry:  func() (*authreg.Manager, error) { return e.manager, nil },
		Daemon:    func() (*client.Client, error) { return client.New(e.paths.Socket), nil },
		Terminal:  func(string) (ceremony.Prompter, error) { return e.terminal() },
		SlackClient: func(o slackapi.Options) *slackapi.Client {
			return e.slack(o)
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

// doc decodes a successful finite document.
func (r result) doc(t *testing.T) map[string]any {
	t.Helper()
	require.Equal(t, 0, r.code, r.stderr)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(r.stdout), &m), r.stdout)
	return m
}

// failure decodes the stderr failure line.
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

// put stores a login whose consent code is "code-"+name.
func (e *env) put(name, team, user string) {
	e.t.Helper()
	v, err := authreg.NewConsentVerifier(rand.Reader, "code-"+name)
	require.NoError(e.t, err)
	_, err = e.manager.Put(e.t.Context(), authreg.NewLogin{
		Name: name, Workspace: name + ".slack.com", TeamID: team, UserID: user,
		XOXC: "xoxc-secret-" + name, XOXD: "xoxd-secret-" + name, Consent: v,
	})
	require.NoError(e.t, err)
}
