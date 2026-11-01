package harness

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
)

// Roots are one run's private directories; nothing outside Dir is used.
type Roots struct {
	Dir    string
	Config string
	Data   string
	Socket string
	Home   string
}

// NewRoots lays out the run's directories under dir.
func NewRoots(dir string) Roots {
	return Roots{
		Dir:    dir,
		Config: filepath.Join(dir, "config"),
		Data:   filepath.Join(dir, "data"),
		Socket: filepath.Join(dir, "run", "d.sock"),
		Home:   filepath.Join(dir, "home"),
	}
}

// Env is the complete environment for a harness process. Nothing is
// inherited, so the user's SLACK_CLI_*, HOME, and XDG settings cannot leak
// in; extra adds variables such as the smoke cookie.
func (r Roots) Env(extra ...string) []string {
	return append([]string{
		"PATH=/usr/bin:/bin",
		"HOME=" + r.Home,
		"TMPDIR=" + filepath.Join(r.Home, "tmp"),
		"XDG_CONFIG_HOME=" + filepath.Join(r.Home, "xdg-config"),
		"XDG_DATA_HOME=" + filepath.Join(r.Home, "xdg-data"),
		"XDG_STATE_HOME=" + filepath.Join(r.Home, "xdg-state"),
		"XDG_CACHE_HOME=" + filepath.Join(r.Home, "xdg-cache"),
		"XDG_RUNTIME_DIR=" + filepath.Join(r.Home, "xdg-runtime"),
		config.EnvConfigDir + "=" + r.Config,
		config.EnvDataDir + "=" + r.Data,
		config.EnvSocket + "=" + r.Socket,
		config.EnvSmoke + "=1",
	}, extra...)
}

// Create makes the directories and the smoke-root marker that turns on the
// smoke overrides.
func (r Roots) Create() error {
	for _, d := range []string{r.Config, r.Data, filepath.Join(r.Home, "tmp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	return os.WriteFile(filepath.Join(r.Config, config.SmokeMarker), nil, 0o600)
}

// Contains reports whether path lies inside the run directory.
func (r Roots) Contains(path string) bool {
	rel, err := filepath.Rel(r.Dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// Build compiles the working tree's binary into dir.
func Build(ctx context.Context, dir string) (string, error) {
	root, err := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Dir}}").Output()
	if err != nil {
		return "", fmt.Errorf("locate module root: %w", err)
	}
	bin := filepath.Join(dir, "slack-cli")
	cmd := exec.CommandContext(ctx, "go", "build", "-mod=vendor", "-o", bin, "./cmd/slack-cli")
	cmd.Dir = strings.TrimSpace(string(root))
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := cmd.CombinedOutput(); err != nil {
		return "", fmt.Errorf("go build: %w\n%s", err, out)
	}
	return bin, nil
}

// Result is one CLI run. Stdout and Stderr are raw for parsing; print them
// only through the harness's redactor.
type Result struct {
	Args   []string
	Exit   int
	Stdout []byte
	Stderr []byte
}

func runCLI(ctx context.Context, bin string, env []string, args ...string) (Result, error) {
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Env = env
	cmd.Stdin = nil
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	res := Result{Args: args, Stdout: stdout.Bytes(), Stderr: stderr.Bytes()}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		res.Exit = exitErr.ExitCode()
		return res, nil
	}
	return res, err
}

// lockedBuffer collects the daemon's log from its stderr.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// daemonProc is the harness's own daemon, started from the built binary.
type daemonProc struct {
	cmd  *exec.Cmd
	log  *lockedBuffer
	done chan error
}

// startDaemon runs `slack-cli daemon` on the roots and waits for health.
func startDaemon(ctx context.Context, bin string, roots Roots) (*daemonProc, error) {
	d := &daemonProc{log: &lockedBuffer{}, done: make(chan error, 1)}
	d.cmd = exec.Command(bin, "daemon") //nolint:noctx // stopped by signal in stop, not by a context
	d.cmd.Env = roots.Env()
	d.cmd.Stderr = d.log
	if err := d.cmd.Start(); err != nil {
		return nil, err
	}
	go func() { d.done <- d.cmd.Wait() }()

	c := client.New(roots.Socket)
	deadline := time.Now().Add(10 * time.Second)
	for {
		hctx, cancel := context.WithTimeout(ctx, time.Second)
		_, err := c.Health(hctx)
		cancel()
		if err == nil {
			return d, nil
		}
		select {
		case exitErr := <-d.done:
			d.done <- exitErr
			return d, errors.Join(errors.New("daemon exited before becoming healthy"), exitErr)
		case <-ctx.Done():
			return d, ctx.Err()
		case <-time.After(100 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			return d, fmt.Errorf("daemon not healthy after 10s: %w", err)
		}
	}
}

// stop sends SIGTERM and waits; a daemon that ignores it is killed and the
// stop fails.
func (d *daemonProc) stop() error {
	select {
	case err := <-d.done:
		return errors.Join(errors.New("daemon had already exited"), err)
	default:
	}
	_ = d.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-d.done:
		if err != nil {
			return fmt.Errorf("daemon exit: %w", err)
		}
		return nil
	case <-time.After(10 * time.Second):
		_ = d.cmd.Process.Kill()
		exit := <-d.done
		return fmt.Errorf("daemon ignored SIGTERM for 10s and was killed: %w", exit)
	}
}
