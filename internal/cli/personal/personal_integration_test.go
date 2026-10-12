//go:build integration

package personal_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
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
	fakeXOXC = "xoxc-1111-2222-3333-personal"
	fakeXOXD = "xoxd-Personal/Cookie=="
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

func TestOrganizationThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0ORG", "U0SELF")
	now := time.Now()
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: now.Add(-time.Hour).Unix()})
	first := fmt.Sprintf("%d.000100", now.Add(-2*time.Minute).Unix())
	second := fmt.Sprintf("%d.000200", now.Add(-time.Minute).Unix())
	ws.Post("C1", fakeslack.SimMessage{TS: first, User: "U0SELF", Text: "first"})
	ws.Post("C1", fakeslack.SimMessage{TS: second, User: "U0SELF", Text: "second"})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServePersonal(ws)
	sock := srv.ServeSocket()

	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0ORG", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code, "reloads the daemon")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sock.WaitConnected(ctx, 1))
	require.Eventually(t, func() bool {
		var sections wire.SectionList
		r := e.run("sections", "list")
		saved := e.run("saved", "list")
		return e.run("messages", "get", "C1", second).code == 0 && r.code == 0 &&
			json.Unmarshal([]byte(r.stdout), &sections) == nil && len(sections.Items) == 3 &&
			saved.code == 0 && !strings.Contains(saved.stdout, `"freshness"`)
	}, 30*time.Second, 20*time.Millisecond, "history, the sidebar, and saved items refreshed")

	for _, code := range []string{"", "wrong"} {
		args := []string{"sections", "create", "Work"}
		if code != "" {
			args = append(args, "--consent-code", code)
		}
		assert.Equal(t, "consent", e.run(args...).failure(t)["class"], code)
	}
	assert.Empty(t, srv.RequestsFor("users.channelSections.create"), "a refused consent code sends nothing")
	consented := func(args ...string) []string { return append(args, "--consent-code", "code-sim") }

	due := now.Add(time.Hour).Unix()
	var item wire.SavedWritten
	e.run(consented("saved", "add", "#general", first, "--due", strconv.FormatInt(due, 10))...).decode(t, &item)
	assert.Equal(t, time.Unix(due, 0).UTC().Format(time.RFC3339), item.Item.DueAt)
	var list wire.SavedList
	e.run("saved", "list", "--conversation", "C1").decode(t, &list)
	require.Len(t, list.Items, 1, "readable at once")
	assert.Equal(t, first, list.Items[0].TS)
	assert.Empty(t, list.Freshness, "saved items were refreshed since sync started")
	e.run(consented("saved", "complete", "C1", first)...).decode(t, &item)
	assert.Equal(t, wire.SavedCompleted, item.Item.State)
	e.run("saved", "list", "--state", "open").decode(t, &list)
	assert.Empty(t, list.Items)
	var removed wire.SavedRemoved
	e.run(consented("saved", "remove", "C1", first)...).decode(t, &removed)
	e.run("saved", "list").decode(t, &list)
	assert.Empty(t, list.Items)

	at := now.Add(2 * time.Hour).UTC().Truncate(time.Second)
	e.run(consented("reminders", "add", "--text", "stand up", "--at", at.Format(time.RFC3339))...).decode(t, &item)
	assert.Equal(t, "reminder", item.Item.Type)
	assert.Equal(t, at.Format(time.RFC3339), item.Item.DueAt)
	e.run("reminders", "list").decode(t, &list)
	require.Len(t, list.Items, 1)
	assert.Equal(t, "stand up", list.Items[0].Text)
	e.run(consented("reminders", "complete", item.Item.ID)...).decode(t, &item)
	assert.Equal(t, wire.SavedCompleted, item.Item.State)
	e.run(consented("reminders", "delete", item.Item.ID)...).decode(t, &removed)
	e.run("reminders", "list").decode(t, &list)
	assert.Empty(t, list.Items)

	var marked wire.ReadMarked
	e.run(consented("read", "mark", "C1")...).decode(t, &marked)
	assert.Equal(t, second, marked.LastRead)
	var conv wire.ConversationReply
	e.run("conversations", "get", "C1").decode(t, &conv)
	assert.Equal(t, second, conv.LastRead)
	e.run(consented("read", "unmark", "C1", "--ts", second)...).decode(t, &marked)
	assert.Less(t, marked.LastRead, second)
	assert.Greater(t, marked.LastRead, first)
	e.run("conversations", "get", "C1").decode(t, &conv)
	assert.Equal(t, marked.LastRead, conv.LastRead)

	var sec wire.SectionWritten
	e.run(consented("sections", "create", "Work", "--emoji", "rocket")...).decode(t, &sec)
	id := sec.Section.ID
	e.run(consented("sections", "add", id, "#general")...).decode(t, &sec)
	assert.Equal(t, []string{"C1"}, sec.Section.Conversations)
	e.run(consented("sections", "move", id, "--after", "Lstars")...).decode(t, &sec)
	var sections wire.SectionList
	e.run("sections", "list").decode(t, &sections)
	require.Len(t, sections.Items, 4)
	assert.Equal(t, []string{"Lstars", id}, []string{sections.Items[0].ID, sections.Items[1].ID})
	e.run(consented("sections", "remove", id, "C1")...).decode(t, &sec)
	assert.Empty(t, sec.Section.Conversations)
	var deleted wire.SectionDeleted
	e.run(consented("sections", "delete", id)...).decode(t, &deleted)
	e.run("sections", "list").decode(t, &sections)
	assert.Len(t, sections.Items, 3)

	f := e.run(consented("sections", "rename", "Lchannels", "Mine")...).failure(t)
	assert.Equal(t, "usage", f["class"])
	assert.Empty(t, srv.RequestsFor("users.channelSections.set")[1:], "only the move was sent")
}
