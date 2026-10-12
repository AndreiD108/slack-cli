// Package harness runs the smoke lanes against SmokeWorkspace: the built
// binary on private roots, its own daemon, a pinned team, run-scoped
// fixtures with a cleanup stack, and redacted diagnostics.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
)

// EnvWorkspace names the smoke workspace host; the other two smoke
// variables are config.EnvSmokeXOXD and config.EnvSmokeConsent.
const EnvWorkspace = "SLACK_CLI_SMOKE_WORKSPACE"

const credentialsHint = "run `make test-smoke`, which sources ~/.config/slack-cli-smoke/env (mode 600, outside the repo); " +
	"the file exports SLACK_CLI_SMOKE_XOXD (URL-decoded d cookie from a browser session on SmokeWorkspace), " +
	"SLACK_CLI_SMOKE_CONSENT, and SLACK_CLI_SMOKE_WORKSPACE"

// Harness is one smoke run: built binary, roots, daemon, and the login.
type Harness struct {
	RunID     RunID
	Roots     Roots
	Workspace string
	// Login is the `auth login` run that set up the session.
	Login Result

	bin     string
	consent string
	xoxd    string
	direct  *direct
	cliEnv  []string
	redact  *Redactor
	daemon  *daemonProc
	suite   Stack
	serial  sync.Mutex
}

var (
	once     sync.Once
	shared   *Harness
	setupErr error
)

// Setup returns the run's harness, setting it up on first use. A setup
// failure fails every lane that asks, with the same redacted reason.
func Setup(t testing.TB) *Harness {
	t.Helper()
	once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		shared, setupErr = setup(ctx)
	})
	if setupErr != nil {
		t.Fatalf("smoke setup failed: %v", setupErr)
	}
	return shared
}

// Finish stops the daemon and removes the roots after m.Run. It returns the
// process exit code: a passing run with a failed cleanup or a secret in the
// daemon log exits 1.
func Finish(code int) int {
	if shared == nil {
		return code
	}
	return shared.finish(code, os.Stderr)
}

func (h *Harness) finish(code int, stderr io.Writer) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	failures := h.suite.Run(ctx)
	for _, f := range failures {
		_, _ = fmt.Fprintln(stderr, "smoke:", h.redact.String(f.Error()))
	}
	if len(failures) > 0 && code == 0 {
		code = 1
	}
	return code
}

func setup(ctx context.Context) (*Harness, error) {
	vars := map[string]string{}
	var missing []string
	for _, name := range []string{config.EnvSmokeXOXD, config.EnvSmokeConsent, EnvWorkspace} {
		if vars[name] = os.Getenv(name); vars[name] == "" {
			missing = append(missing, name)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("%s not set; %s", strings.Join(missing, ", "), credentialsHint)
	}

	workspace, err := CheckWorkspace(vars[EnvWorkspace])
	if err != nil {
		return nil, err
	}
	Workspace = workspace

	dir, err := os.MkdirTemp("", "slack-cli-smoke-")
	if err != nil {
		return nil, err
	}
	h := &Harness{
		RunID:     NewRunID(time.Now()),
		Roots:     NewRoots(dir),
		Workspace: workspace,
		consent:   vars[config.EnvSmokeConsent],
		xoxd:      vars[config.EnvSmokeXOXD],
		redact:    NewRedactor(vars[config.EnvSmokeXOXD], vars[config.EnvSmokeConsent]),
	}
	h.suite.Add("remove run directory", func(context.Context) error { return os.RemoveAll(dir) })
	h.cliEnv = h.Roots.Env(config.EnvSmokeXOXD+"="+vars[config.EnvSmokeXOXD], config.EnvSmokeConsent+"="+h.consent)
	if err := h.start(ctx); err != nil {
		// h is kept so Finish still stops the daemon and removes the roots.
		return h, errors.New(h.redact.String(err.Error()))
	}
	return h, nil
}

func (h *Harness) start(ctx context.Context) error {
	if err := h.Roots.Create(); err != nil {
		return err
	}
	bin, err := Build(ctx, h.Roots.Dir)
	if err != nil {
		return err
	}
	h.bin = bin
	if err := h.checkPaths(ctx); err != nil {
		return err
	}

	if err := h.launchDaemon(ctx); err != nil {
		return err
	}

	h.Login, err = runCLI(ctx, bin, h.cliEnv, "auth", "login", h.Workspace, "--history-days", SmokeHistoryDays)
	if err != nil || h.Login.Exit != 0 {
		return fmt.Errorf("auth login %s: %s", h.Workspace, h.describe(h.Login, err))
	}
	TeamID, err = h.team(ctx)
	return err
}

// launchDaemon starts the run's daemon and registers its stop; a daemon
// that never started has nothing to stop.
func (h *Harness) launchDaemon(ctx context.Context) error {
	d, err := startDaemon(ctx, h.bin, h.Roots)
	if d == nil {
		return fmt.Errorf("start daemon: %w", err)
	}
	h.daemon = d
	h.suite.Add("stop daemon", func(context.Context) error { return h.stopDaemon() })
	if err != nil {
		return fmt.Errorf("%w\ndaemon log:\n%s", err, h.DaemonLog())
	}
	return nil
}

// checkPaths proves the binary resolves every path inside the run directory.
func (h *Harness) checkPaths(ctx context.Context) error {
	res, err := runCLI(ctx, h.bin, h.Roots.Env(), "paths")
	if err != nil || res.Exit != 0 {
		return fmt.Errorf("slack-cli paths: %s", h.describe(res, err))
	}
	var p config.Paths
	if err := json.Unmarshal(res.Stdout, &p); err != nil {
		return fmt.Errorf("slack-cli paths: %w", err)
	}
	for _, path := range []string{p.Socket, p.DataDir, p.ConfigDir} {
		if !h.Roots.Contains(path) {
			return fmt.Errorf("slack-cli resolved %s outside the run directory %s", path, h.Roots.Dir)
		}
	}
	return nil
}

// RestartDaemon stops the run's daemon and starts a new one on the same
// roots, as a service restart does; the login and archive are kept.
func (h *Harness) RestartDaemon(ctx context.Context) error {
	if err := h.StopDaemon(); err != nil {
		return err
	}
	return h.StartDaemon(ctx)
}

// StopDaemon stops the run's daemon; no command works until StartDaemon.
// The stopped daemon's log is checked for secrets like at the end of the
// run. A lane that stops the daemon starts it again before it ends.
func (h *Harness) StopDaemon() error {
	if err := h.stopDaemon(); err != nil {
		return fmt.Errorf("stop daemon: %w", err)
	}
	return nil
}

// StartDaemon starts a new daemon on the run's roots after StopDaemon.
func (h *Harness) StartDaemon(ctx context.Context) error {
	d, err := startDaemon(ctx, h.bin, h.Roots)
	if d == nil {
		return fmt.Errorf("start daemon: %w", err)
	}
	h.daemon = d
	if err != nil {
		return fmt.Errorf("%w\ndaemon log:\n%s", err, h.DaemonLog())
	}
	return nil
}

// stopDaemon stops the daemon and fails if its log ever held a secret.
func (h *Harness) stopDaemon() error {
	err := h.daemon.stop()
	if containsSecret(h.daemon.log.String(), h.redact) {
		err = errors.Join(err, errors.New("the daemon log contains a secret value or Slack token"))
	}
	return err
}

func containsSecret(s string, r *Redactor) bool {
	for _, secret := range r.secrets {
		if strings.Contains(s, secret) {
			return true
		}
	}
	return strings.Contains(s, "xoxc-") || strings.Contains(s, "xoxd-")
}

// DaemonLog is the daemon's log so far, redacted.
func (h *Harness) DaemonLog() string { return h.redact.String(h.daemon.log.String()) }

// Redact scrubs s for printing.
func (h *Harness) Redact(s string) string { return h.redact.String(s) }

// Daemon is a client for the harness daemon's socket.
func (h *Harness) Daemon() *client.Client { return client.New(h.Roots.Socket) }

// RequireTeam fails unless the active login's team is the pinned one.
// Every mutation runs it first.
func (h *Harness) RequireTeam(ctx context.Context) error {
	_, err := h.team(ctx)
	return err
}

// team is the active login's team id once it matches the pin.
func (h *Harness) team(ctx context.Context) (string, error) {
	res, err := runCLI(ctx, h.bin, h.Roots.Env(), "auth", "status")
	if err != nil || res.Exit != 0 {
		return "", fmt.Errorf("auth status: %s", h.describe(res, err))
	}
	var status struct {
		TeamID string `json:"team_id"`
	}
	if err := json.Unmarshal(res.Stdout, &status); err != nil {
		return "", fmt.Errorf("auth status: %w", err)
	}
	return status.TeamID, CheckTeam(status.TeamID)
}

// describe is a redacted one-line account of a failed run.
func (h *Harness) describe(res Result, err error) string {
	if err != nil {
		return h.redact.String(err.Error())
	}
	return fmt.Sprintf("exit %d; stderr: %s; stdout: %s", res.Exit,
		h.redact.String(strings.TrimSpace(string(res.Stderr))), h.redact.String(strings.TrimSpace(string(res.Stdout))))
}
