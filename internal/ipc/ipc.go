// Package ipc is the local transport between the CLI and the daemon: HTTP/1.1
// over an owner-only Unix socket, versioned by a protocol header.
package ipc

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

// Protocol is the IPC protocol version. Bump it on any incompatible change to
// routes or wire types; the daemon rejects clients of another version.
const Protocol = 13

// ProtocolHeader carries Protocol on every request and response.
const ProtocolHeader = "X-Slack-CLI-Protocol"

const probeTimeout = 500 * time.Millisecond

// Listener is the daemon's socket listener. It holds an exclusive lock beside
// the socket until Release, so only one daemon serves a socket path.
type Listener struct {
	*net.UnixListener
	lock *os.File
}

// Close stops listening and removes the socket; the lock stays held, so no
// second daemon starts while requests drain.
func (l *Listener) Close() error { return l.UnixListener.Close() }

// Release closes the listener if still open and releases the lock.
func (l *Listener) Release() error {
	_ = l.UnixListener.Close()
	return l.lock.Close()
}

// Listen binds the daemon socket at path: the directory is created 0700 and
// must be private to this user, the socket is 0600, and a stale socket left
// by a dead daemon is replaced.
func Listen(path string) (*Listener, error) {
	dir := filepath.Dir(path)
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(path+".lock", os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		return nil, listenErr("cannot open the daemon lock file", path, err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, failure.New(failure.Daemon, "another slack-cli daemon already serves "+path,
				"use the running daemon; stop it first if a new one must start").
				WithDetails(map[string]any{"socket": path})
		}
		return nil, listenErr("cannot lock the daemon socket", path, err)
	}
	ln, err := bind(path)
	if err != nil {
		_ = lock.Close()
		return nil, err
	}
	return &Listener{UnixListener: ln, lock: lock}, nil
}

func bind(path string) (*net.UnixListener, error) {
	if err := clearStale(path); err != nil {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, listenErr("cannot bind the daemon socket", path, err)
	}
	if err := os.Chmod(path, 0o600); err != nil {
		_ = ln.Close()
		return nil, listenErr("cannot restrict the daemon socket to its owner", path, err)
	}
	return ln, nil
}

// clearStale removes a socket nobody accepts on. Only ECONNREFUSED proves a
// socket dead; any other probe result is fatal.
func clearStale(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return listenErr("cannot inspect the daemon socket path", path, err)
	}
	if info.Mode().Type() != fs.ModeSocket {
		return failure.New(failure.Daemon, path+" exists and is not a socket",
			fmt.Sprintf("move that file away, or set %s to another path for both the daemon and the CLI", config.EnvSocket)).
			WithDetails(map[string]any{"socket": path})
	}
	probe := net.Dialer{Timeout: probeTimeout}
	conn, err := probe.DialContext(context.Background(), "unix", path)
	if err == nil {
		_ = conn.Close()
		return failure.New(failure.Daemon, "another process already accepts connections on "+path,
			"use the running daemon; stop it first if a new one must start").
			WithDetails(map[string]any{"socket": path})
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return listenErr("cannot tell whether the existing daemon socket is stale", path, err)
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return listenErr("cannot remove the stale daemon socket", path, err)
	}
	return nil
}

// privateDir creates dir 0700 when missing and requires an existing one to be
// a real directory owned by this user with no group or other access.
func privateDir(dir string) error {
	_, statErr := os.Lstat(dir)
	if errors.Is(statErr, fs.ErrNotExist) {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return listenErr("cannot create the daemon socket directory", dir, err)
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return listenErr("cannot restrict the daemon socket directory", dir, err)
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return listenErr("cannot inspect the daemon socket directory", dir, err)
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	if !info.IsDir() || !ok || int(st.Uid) != os.Getuid() || info.Mode().Perm()&0o077 != 0 {
		return failure.New(failure.Daemon,
			fmt.Sprintf("daemon socket directory %s must be a directory owned by you with mode 0700", dir),
			fmt.Sprintf("run `chmod 700 %s` if you own it, or set %s to a path inside a private directory", dir, config.EnvSocket)).
			WithDetails(map[string]any{"directory": dir, "mode": info.Mode().String()})
	}
	return nil
}

// Dial connects to the daemon socket at path.
func Dial(ctx context.Context, path string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "unix", path)
}

func listenErr(message, path string, err error) error {
	return failure.Wrap(failure.Daemon, message, "fix the cause in details, then start the daemon again", err).
		WithDetails(map[string]any{"path": path, "cause": err.Error()})
}
