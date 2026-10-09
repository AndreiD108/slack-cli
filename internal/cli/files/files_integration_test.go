//go:build integration

package files_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/daemon"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	fakeXOXC = "xoxc-1111-2222-3333-files"
	fakeXOXD = "xoxd-Files/Cookie=="
)

// startDaemon runs the real daemon on e's paths with Slack clients pointed at
// slackURL; the CLI and the daemon share the system machine identity.
func startDaemon(t *testing.T, e *env, slackURL string) {
	t.Helper()
	sockDir, err := os.MkdirTemp("", "sc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	e.paths.Socket = filepath.Join(sockDir, "d.sock")
	e.manager = authreg.NewManager(authreg.NewStore(authreg.StoreOptions{Dir: e.paths.ConfigDir}))
	t.Setenv(config.EnvSocket, e.paths.Socket)
	t.Setenv(config.EnvConfigDir, e.paths.ConfigDir)
	t.Setenv(config.EnvDataDir, e.paths.DataDir)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- daemon.Run(ctx, daemon.Options{
			Version: "test", Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
			NewClient: func(o slackapi.Options) *slackapi.Client {
				o.BaseURL, o.Interval = slackURL, time.Millisecond
				return slackapi.New(o)
			},
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			assert.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Error("daemon did not stop")
		}
	})
	require.Eventually(t, func() bool { _, err := os.Stat(e.paths.Socket); return err == nil }, 5*time.Second, 10*time.Millisecond)
}

// decode requires success and decodes the stdout document into out, zeroed
// first so an omitted field never keeps an earlier value.
func (r result) decode(t *testing.T, out any) {
	t.Helper()
	reflect.ValueOf(out).Elem().SetZero()
	require.Equal(t, 0, r.code, r.stderr)
	require.NoError(t, json.Unmarshal([]byte(r.stdout), out), r.stdout)
}

func TestUploadAndDownloadThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0FIL", "U0SELF")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: time.Now().Add(-time.Hour).Unix()})
	ws.DelayShares(1)
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServeFiles(ws)
	sock := srv.ServeSocket()

	e := newEnv(t)
	t.Setenv(config.EnvUploadLimit, "1")
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0FIL", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))
	require.Eventually(t, func() bool { return e.run("conversations", "get", "C1").code == 0 }, 30*time.Second, 20*time.Millisecond)

	work := t.TempDir()
	t.Chdir(work)
	body := []byte("synthetic attachment\n")
	require.NoError(t, os.WriteFile("note.txt", body, 0o600))
	require.NoError(t, os.WriteFile("big.bin", make([]byte, 1<<20+1), 0o600))
	send := []string{"messages", "send", "#general", "--text", "see attached", "--file", "note.txt", "--file-title", "Note"}

	r := e.run(append(send, "--consent-code", "wrong")...)
	assert.Equal(t, "consent", r.failure(t)["class"])
	assert.Empty(t, srv.RequestsFor("files.getUploadURLExternal"), "a refused consent code uploads nothing")
	assert.Empty(t, srv.RequestsFor("files.upload_bytes"))

	f := e.run("messages", "send", "C1", "--file", "big.bin", "--consent-code", "code-sim").failure(t)
	assert.Equal(t, "usage", f["class"])
	assert.Contains(t, f["next_step"], config.EnvUploadLimit)
	assert.Empty(t, srv.RequestsFor("files.getUploadURLExternal"), "over the cap: nothing sent")

	var sent wire.MessageWritten
	e.run(append(send, "--consent-code", "code-sim")...).decode(t, &sent)
	require.Len(t, sent.Files, 1)
	assert.Equal(t, "Bearer "+fakeXOXC, srv.RequestsFor("files.upload_bytes")[0].Auth)
	done := srv.RequestsFor("files.completeUploadExternal")
	require.Len(t, done, 1)
	assert.Equal(t, "see attached", done[0].Form.Get("initial_comment"))

	var msg wire.MessageReply
	e.run("messages", "get", "C1", sent.TS).decode(t, &msg)
	require.Len(t, msg.Message.Files, 1, "readable at once")
	assert.Equal(t, sent.Files[0], msg.Message.Files[0].ID)

	f = e.run("files", "download", sent.Files[0], "--out", ".").failure(t)
	assert.Equal(t, "conflict", f["class"], "note.txt exists here and is never replaced")
	require.NoError(t, os.Mkdir("back", 0o700))
	var got wire.FileDownloaded
	e.run("files", "download", sent.Files[0], "--out", "back").decode(t, &got)
	assert.Equal(t, filepath.Join(work, "back", "note.txt"), got.Path, "relative --out resolved against the caller's directory")
	assert.Equal(t, int64(len(body)), got.Bytes)
	assert.Equal(t, []wire.FileMessage{{Conversation: "C1", TS: sent.TS}}, got.Messages)
	b, err := os.ReadFile(got.Path)
	require.NoError(t, err)
	assert.Equal(t, body, b)
	dl := srv.RequestsFor("files.download")
	require.Len(t, dl, 1, "the conflict was found before any download")
	assert.Equal(t, "Bearer "+fakeXOXC, dl[0].Auth)
	assert.Contains(t, dl[0].Cookie, "d=")

	f = e.run("files", "download", "F9999999", "--out", ".").failure(t)
	assert.Equal(t, "not_found", f["class"])
	assert.Contains(t, f["next_step"], "messages get")
	require.NoError(t, os.Remove("note.txt"))
	var replayed wire.MessageWritten
	e.run(append(send, "--consent-code", "code-sim", "--attempt-id", sent.AttemptID)...).decode(t, &replayed)
	assert.Equal(t, sent, replayed, "a replay needs no source file")
	assert.Len(t, srv.RequestsFor("files.upload_bytes"), 1)
}
