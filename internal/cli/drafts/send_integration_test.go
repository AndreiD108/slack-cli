//go:build integration

package drafts_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDraftPublicationReplayAfterDaemonRestart(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0DRAFT", "U0SELF")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: time.Now().Add(-time.Hour).Unix()})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServeFiles(ws)
	srv.ServePersonal(ws)
	srv.ServeDrafts(ws)
	srv.ServeSocket()
	e := newEnv(t)
	stop := startDaemon(t, e, srv.URL)
	e.put("sim", "T0DRAFT", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code)
	require.Eventually(t, func() bool { return e.run("conversations", "get", "C1").code == 0 }, 10*time.Second, 10*time.Millisecond)
	require.Equal(t, 0, e.run("sync", "disable").code)
	path := filepath.Join(t.TempDir(), "send.txt")
	require.NoError(t, os.WriteFile(path, []byte("synthetic send attachment"), 0o600))
	var made wire.DraftWritten
	e.run("drafts", "create", "C1", "--text", "*Native* <@U0SELF>", "--file", path).decode(t, &made)
	args := []string{"drafts", "send", made.Draft.ID, "--version", made.Draft.Version, "--attempt-id", "cli-send-restart"}
	assert.Equal(t, "consent", e.run(args...).failure(t)["class"])
	assert.Equal(t, "consent", e.run(append(args, "--consent-code", "wrong")...).failure(t)["class"])
	assert.Empty(t, srv.RequestsFor("files.share"))
	args = append(args, "--consent-code", "code-sim")
	var sent wire.DraftSent
	e.run(args...).decode(t, &sent)
	assert.Equal(t, "sent", sent.State)
	assert.False(t, sent.CleanupPending)
	assert.Equal(t, 0, e.run("messages", "get", "C1", sent.TS).code)
	assert.Equal(t, "not_found", e.run("drafts", "get", made.Draft.ID).failure(t)["class"])
	stop()
	startDaemon(t, e, srv.URL)
	var replay wire.DraftSent
	e.run(args...).decode(t, &replay)
	assert.Equal(t, sent, replay)
	assert.Len(t, srv.RequestsFor("files.share"), 1)
	var attempt struct {
		Attempt map[string]any
	}
	e.run("attempts", "get", "cli-send-restart").decode(t, &attempt)
	assert.Equal(t, "confirmed", attempt.Attempt["state"])
	assert.NotContains(t, attempt.Attempt, "snapshot")
	assert.NotEmpty(t, attempt.Attempt["result"])
}
