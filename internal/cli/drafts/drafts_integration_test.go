//go:build integration

package drafts_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestDraftCommandsThroughDaemon(t *testing.T) {
	ws := fakeslack.NewWorkspace("T0DRAFT", "U0SELF")
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true, Created: time.Now().Add(-time.Hour).Unix()})
	scheduled := ws.PutDraft(fakeslack.SimDraft{FromComposer: true, Scheduled: 1900000000, Blocks: json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"text","text":"scheduled"}]}]}]`), Destinations: json.RawMessage(`[{"channel_id":"C1"}]`), FileIDs: []string{}})
	srv := fakeslack.New(fakeXOXC, fakeXOXD)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeWrites(ws)
	srv.ServeFiles(ws)
	srv.ServePersonal(ws)
	srv.ServeDrafts(ws)
	srv.ServeSocket()
	e := newEnv(t)
	startDaemon(t, e, srv.URL)
	e.put("sim", "T0DRAFT", "U0SELF", fakeXOXC, fakeXOXD)
	require.Equal(t, 0, e.run("sync", "enable").code)
	require.Eventually(t, func() bool {
		r := e.run("drafts", "get", scheduled.ID)
		return e.run("conversations", "get", "C1").code == 0 && r.code == 0 && !strings.Contains(r.stdout, `"freshness"`)
	}, 10*time.Second, 10*time.Millisecond, "drafts listed once: no freshness")
	require.Zero(t, e.run("inbox", "create", "probe").code)

	var scheduledRead wire.DraftReply
	e.run("drafts", "get", scheduled.ID).decode(t, &scheduledRead)
	assert.Empty(t, scheduledRead.Freshness)
	assert.Equal(t, "scheduled", scheduledRead.Draft.State)
	assert.NotEmpty(t, scheduledRead.Draft.ScheduledAt)
	assert.Equal(t, "consent", e.run("drafts", "delete", scheduled.ID, "--version", scheduled.Version).failure(t)["class"])
	assert.Empty(t, srv.RequestsFor("drafts.delete"))

	path := filepath.Join(t.TempDir(), "note.txt")
	require.NoError(t, os.WriteFile(path, []byte("synthetic unpublished file"), 0o600))
	args := []string{"drafts", "create", "C1", "--text", "*Bold* <@U0SELF>", "--file", path, "--attempt-id", "cli-draft-create"}
	var made wire.DraftWritten
	e.run(args...).decode(t, &made)
	require.Len(t, made.Draft.Files, 1)
	assert.Equal(t, "ordinary", made.Draft.State)
	require.NoError(t, os.Remove(path))
	var replay wire.DraftWritten
	e.run(args...).decode(t, &replay)
	assert.Equal(t, made, replay)
	assert.Len(t, srv.RequestsFor("files.getUploadURLExternal"), 1)
	assert.Len(t, srv.RequestsFor("drafts.create"), 1)
	assert.Empty(t, srv.RequestsFor("chat.postMessage"))

	// With sync off, list/get must neither contact Slack nor wait for freshness.
	require.Equal(t, 0, e.run("sync", "disable").code)
	before := len(srv.Requests())
	var local wire.DraftReply
	e.run("drafts", "get", made.Draft.ID).decode(t, &local)
	assert.Equal(t, made.Draft, local.Draft)
	require.Len(t, local.Freshness, 1)
	local.Freshness[0].NewestTS = ""
	assert.Equal(t, wire.Freshness{Scope: wire.ScopeLogin, State: wire.FreshStale, Reason: wire.ReasonSyncDisabled}, local.Freshness[0])
	var first, second wire.DraftList
	e.run("drafts", "list", "--limit", "1").decode(t, &first)
	require.Len(t, first.Items, 1)
	require.NotEmpty(t, first.NextCursor)
	e.run("drafts", "list", "--limit", "1", "--cursor", first.NextCursor).decode(t, &second)
	require.Len(t, second.Items, 1)
	assert.NotEqual(t, first.Items[0].ID, second.Items[0].ID)
	assert.Len(t, srv.Requests(), before)

	var edited wire.DraftWritten
	e.run("drafts", "edit", made.Draft.ID, "--version", made.Draft.Version, "--text", "replacement").decode(t, &edited)
	assert.Equal(t, made.Draft.Files, edited.Draft.Files)
	assert.Equal(t, "conflict", e.run("drafts", "edit", made.Draft.ID, "--version", made.Draft.Version, "--text", "stale").failure(t)["class"])
	var deleted wire.DraftDeleted
	e.run("drafts", "delete", edited.Draft.ID, "--version", edited.Draft.Version).decode(t, &deleted)
	assert.Equal(t, "not_found", e.run("drafts", "get", deleted.ID).failure(t)["class"])
	assert.Equal(t, "consent", e.run("messages", "send", "C1", "--text", "not authorized").failure(t)["class"])
	assert.Empty(t, srv.RequestsFor("chat.postMessage"))

	at := time.Now().Add(time.Hour).Truncate(time.Second)
	atOffset := at.In(time.FixedZone("fixture", 2*3600)).Format(time.RFC3339)
	scheduleArgs := []string{"drafts", "schedule", scheduled.ID, "--version", scheduled.Version, "--at", atOffset, "--attempt-id", "cli-schedule-1"}
	assert.Equal(t, "consent", e.run(scheduleArgs...).failure(t)["class"])
	assert.Equal(t, "consent", e.run(append(scheduleArgs, "--consent-code", "wrong")...).failure(t)["class"])
	var accepted wire.DraftWritten
	e.run(append(scheduleArgs, "--consent-code", "code-sim")...).decode(t, &accepted)
	assert.Equal(t, "scheduled", accepted.Draft.State)
	assert.Equal(t, at.UTC().Format(time.RFC3339), accepted.Draft.ScheduledAt)
	var scheduledEdit wire.DraftWritten
	e.run("drafts", "edit", scheduled.ID, "--version", accepted.Draft.Version, "--text", "scheduled edit", "--consent-code", "code-sim").decode(t, &scheduledEdit)
	assert.Equal(t, accepted.Draft.ScheduledAt, scheduledEdit.Draft.ScheduledAt)
	assert.Equal(t, "consent", e.run("drafts", "delete", scheduled.ID, "--version", scheduledEdit.Draft.Version, "--consent-code", "").failure(t)["class"])
	e.run("drafts", "delete", scheduled.ID, "--version", scheduledEdit.Draft.Version, "--consent-code", "code-sim").decode(t, &deleted)
	e.run(append(scheduleArgs, "--consent-code", "code-sim")...).decode(t, &replay)
	assert.Equal(t, accepted, replay)
	assert.Equal(t, "not_found", e.run("drafts", "get", scheduled.ID).failure(t)["class"])
	assert.Empty(t, srv.RequestsFor("chat.postMessage"))

	srv.Inject("drafts.list", fakeslack.SlackError("invalid_auth"))
	assert.Equal(t, "auth", e.run("drafts", "create", "C1", "--text", "expired").failure(t)["class"])
	var expired wire.DraftList
	e.run("drafts", "list").decode(t, &expired)
	require.Len(t, expired.Freshness, 1, "an expired login still reads stored drafts")
	assert.Equal(t, wire.ReasonLoginExpired, expired.Freshness[0].Reason)
	var batch wire.InboxBatch
	e.run("inbox", "read", "probe").decode(t, &batch)
	require.Len(t, batch.Freshness, 1, "an expired login still reads its inbox")
	assert.Equal(t, wire.ReasonLoginExpired, batch.Freshness[0].Reason)
	assert.Equal(t, "auth", e.run("inbox", "create", "late").failure(t)["class"], "management still refuses an expired login")
}
