package ipc

import (
	"context"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// shortDir returns a temp dir short enough for socket paths.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func listen(t *testing.T, path string) *Listener {
	t.Helper()
	ln, err := Listen(path)
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Release() })
	return ln
}

func assertDaemonFailure(t *testing.T, err error, message string) {
	t.Helper()
	require.Error(t, err)
	f := failure.From(err)
	assert.Equal(t, failure.Daemon, f.Class)
	assert.Contains(t, f.Message, message)
}

func TestListenCreatesPrivateDirAndSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "run", "d.sock")
	listen(t, path)

	dir, err := os.Stat(filepath.Dir(path))
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o700), dir.Mode().Perm())
	sock, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, fs.ModeSocket, sock.Mode().Type())
	assert.Equal(t, fs.FileMode(0o600), sock.Mode().Perm())
}

func TestListenReplacesStaleSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "d.sock")
	dead, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	dead.SetUnlinkOnClose(false)
	require.NoError(t, dead.Close())
	_, err = os.Lstat(path)
	require.NoError(t, err, "stale socket file must exist before Listen")

	ln := listen(t, path)
	conn, err := Dial(context.Background(), path)
	require.NoError(t, err)
	_ = conn.Close()
	accepted, err := ln.Accept()
	require.NoError(t, err)
	_ = accepted.Close()
}

func TestListenRefusesLiveSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "d.sock")
	other, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	require.NoError(t, err)
	t.Cleanup(func() { _ = other.Close() })

	_, err = Listen(path)
	assertDaemonFailure(t, err, "already accepts connections")
	_, err = os.Lstat(path)
	assert.NoError(t, err, "live socket must not be removed")
}

func TestListenRefusesSecondDaemon(t *testing.T) {
	path := filepath.Join(shortDir(t), "d.sock")
	listen(t, path)
	_, err := Listen(path)
	assertDaemonFailure(t, err, "another slack-cli daemon already serves")
}

func TestListenAgainAfterRelease(t *testing.T) {
	path := filepath.Join(shortDir(t), "d.sock")
	ln, err := Listen(path)
	require.NoError(t, err)
	require.NoError(t, ln.Close())
	_, err = os.Lstat(path)
	require.ErrorIs(t, err, fs.ErrNotExist, "Close removes the socket")
	_, err = Listen(path)
	assertDaemonFailure(t, err, "another slack-cli daemon already serves")

	require.NoError(t, ln.Release())
	listen(t, path)
}

func TestListenRefusesNonSocket(t *testing.T) {
	path := filepath.Join(shortDir(t), "d.sock")
	require.NoError(t, os.WriteFile(path, []byte("keep"), 0o600))
	_, err := Listen(path)
	assertDaemonFailure(t, err, "is not a socket")
	content, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "keep", string(content))
}

func TestListenRefusesSharedDirectory(t *testing.T) {
	dir := filepath.Join(shortDir(t), "open")
	require.NoError(t, os.Mkdir(dir, 0o700))
	require.NoError(t, os.Chmod(dir, 0o755))
	_, err := Listen(filepath.Join(dir, "d.sock"))
	assertDaemonFailure(t, err, "mode 0700")
	info, err := os.Stat(dir)
	require.NoError(t, err)
	assert.Equal(t, fs.FileMode(0o755), info.Mode().Perm(), "an existing directory is never chmodded")
}

func TestListenRefusesSymlinkedDirectory(t *testing.T) {
	base := shortDir(t)
	real := filepath.Join(base, "real")
	require.NoError(t, os.Mkdir(real, 0o700))
	link := filepath.Join(base, "link")
	require.NoError(t, os.Symlink(real, link))
	_, err := Listen(filepath.Join(link, "d.sock"))
	assertDaemonFailure(t, err, "must be a directory")
}
