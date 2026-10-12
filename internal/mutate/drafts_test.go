package mutate

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"
	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/normalize"
)

func draftText(text string) wire.DraftContent { return wire.DraftContent{Text: &text} }

func (f *fixture) humanDraft(channel string) fakeslack.SimDraft {
	f.t.Helper()
	blocks, err := normalize.DraftBlocks("*Human* <@U0PEER> <https://example.test|link>")
	require.NoError(f.t, err)
	return f.ws.PutDraft(fakeslack.SimDraft{Blocks: blocks, Destinations: json.RawMessage(`[{"channel_id":"` + channel + `"}]`), FileIDs: []string{}, ClientMsgID: "human-client", Attachments: json.RawMessage(`[{"text":"metadata"}]`)})
}

func TestDraftLifecyclePrivateFilesAndReplay(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "note.txt")
	require.NoError(t, os.WriteFile(path, []byte("private synthetic file"), 0o600))
	req := wire.DraftCreateRequest{AttemptID: "draft-create-1", Conversation: "C1", DraftContent: draftText("*Bold* <@U0PEER>")}
	req.Files, req.FileTitles = []string{path}, []string{"Note"}
	made := decode[wire.DraftWritten](t)(f.m.CreateDraft(t.Context(), f.login, req))
	require.Len(t, made.Draft.Files, 1)
	assert.Equal(t, "ordinary", made.Draft.State)
	assert.True(t, made.Draft.Attached)
	assert.Equal(t, "Note", made.Draft.Files[0].Title)
	complete := f.srv.RequestsFor("files.completeUploadExternal")
	require.Len(t, complete, 1)
	assert.False(t, complete[0].Form.Has("channel_id"))
	info, err := f.login.Slack.FileInfo(t.Context(), made.Draft.Files[0].ID)
	require.NoError(t, err)
	assert.Empty(t, info.Shares.Public)
	assert.Empty(t, info.Shares.Private)
	assert.Empty(t, f.srv.RequestsFor("chat.postMessage"))
	assert.Empty(t, f.eventKinds(), "drafts never publish message or draft bus events")
	var messages int
	require.NoError(t, f.st.Reader().QueryRowContext(t.Context(), "SELECT COUNT(*) FROM messages").Scan(&messages))
	assert.Zero(t, messages)
	a := f.attempt(req.AttemptID)
	require.Len(t, a.Uploads, 1)
	assert.Equal(t, "completed", a.Uploads[0].Stage)
	require.NoError(t, os.Remove(path))
	again := decode[wire.DraftWritten](t)(f.m.CreateDraft(t.Context(), f.login, req))
	assert.Equal(t, made, again)
	assert.Len(t, f.srv.RequestsFor("files.getUploadURLExternal"), 1)
	assert.Len(t, f.srv.RequestsFor("drafts.create"), 1)

	edited := decode[wire.DraftWritten](t)(f.m.EditDraft(t.Context(), f.login, wire.DraftEditRequest{AttemptID: "draft-edit-1", ID: made.Draft.ID, Version: made.Draft.Version, DraftContent: draftText("replacement")}))
	assert.Equal(t, made.Draft.Files, edited.Draft.Files)
	detached := decode[wire.DraftWritten](t)(f.m.EditDraft(t.Context(), f.login, wire.DraftEditRequest{AttemptID: "draft-edit-2", ID: edited.Draft.ID, Version: edited.Draft.Version, RemoveFiles: []string{made.Draft.Files[0].ID}}))
	assert.JSONEq(t, string(edited.Draft.Blocks), string(detached.Draft.Blocks))
	assert.Empty(t, detached.Draft.Files)
	deleted := decode[wire.DraftDeleted](t)(f.m.DeleteDraft(t.Context(), f.login, wire.DraftTarget{AttemptID: "draft-delete-1", ID: detached.Draft.ID, Version: detached.Draft.Version}))
	assert.Equal(t, made.Draft.ID, deleted.ID)
	_, err = f.login.Slack.FileInfo(t.Context(), made.Draft.Files[0].ID)
	require.NoError(t, err, "removing references does not delete files")
	row, err := userstate.GetDraft(f.st, t.Context(), team, self, made.Draft.ID)
	require.NoError(t, err)
	assert.True(t, row.Deleted)
	assert.Empty(t, row.Raw)
	_, err = f.m.EditDraft(t.Context(), f.login, wire.DraftEditRequest{AttemptID: "draft-edit-dead", ID: deleted.ID, Version: deleted.Version, DraftContent: draftText("revive")})
	assert.Equal(t, failure.NotFound, failed(t, err).Class)
}

func TestHumanDraftRevisionAndScheduleProtection(t *testing.T) {
	for _, state := range []string{"newer", "scheduled", "sent", "deleted"} {
		t.Run(state, func(t *testing.T) {
			f := newFixture(t)
			human := f.humanDraft("C1")
			expected := human.Version
			human.Version = ""
			switch state {
			case "scheduled":
				human.Scheduled = 1900000000
			case "sent":
				human.Sent = true
			case "deleted":
				human.Deleted = true
			}
			human = f.ws.PutDraft(human)
			for _, deleting := range []bool{false, true} {
				var err error
				id := "guard-edit-1"
				if deleting {
					id = "guard-delete-1"
					_, err = f.m.DeleteDraft(t.Context(), f.login, wire.DraftTarget{AttemptID: id, ID: human.ID, Version: expected})
				} else {
					_, err = f.m.EditDraft(t.Context(), f.login, wire.DraftEditRequest{AttemptID: id, ID: human.ID, Version: expected, DraftContent: draftText("overwrite")})
				}
				want := failure.Conflict
				if state == "scheduled" {
					want = failure.Consent
				}
				if state == "sent" || state == "deleted" {
					want = failure.NotFound
				}
				assert.Equal(t, want, failed(t, err).Class)
				assert.Equal(t, attempts.AttemptFailed, f.attempt(id).State)
			}
			assert.Empty(t, f.srv.RequestsFor("drafts.update"))
			assert.Empty(t, f.srv.RequestsFor("drafts.delete"))
		})
	}
}

func TestDraftOccupiedComposerAndHumanAttachmentEdit(t *testing.T) {
	f := newFixture(t)
	human := f.humanDraft("C1")
	_, err := f.m.CreateDraft(t.Context(), f.login, wire.DraftCreateRequest{AttemptID: "occupied-draft", Conversation: "C1", DraftContent: draftText("other")})
	assert.Equal(t, failure.Conflict, failed(t, err).Class)
	assert.Empty(t, f.srv.RequestsFor("drafts.create"))
	path := filepath.Join(t.TempDir(), "file.txt")
	require.NoError(t, os.WriteFile(path, []byte("human attachment"), 0o600))
	edited := decode[wire.DraftWritten](t)(f.m.EditDraft(t.Context(), f.login, wire.DraftEditRequest{AttemptID: "human-file-edit", ID: human.ID, Version: human.Version, DraftContent: wire.DraftContent{Files: []string{path}}}))
	assert.JSONEq(t, string(human.Blocks), string(edited.Draft.Blocks))
	assert.JSONEq(t, string(human.Attachments), string(edited.Draft.Attachments))
	assert.Equal(t, "C1", edited.Draft.Conversation)
	require.Len(t, edited.Draft.Files, 1)
}

func TestScheduledDraftConsentedEditAndCancel(t *testing.T) {
	f := newFixture(t)
	d := f.humanDraft("C1")
	d.Scheduled, d.FromComposer, d.Version = 1900000000, true, ""
	d = f.ws.PutDraft(d)
	req := wire.DraftEditRequest{AttemptID: "scheduled-edit-1", ID: d.ID, Version: d.Version, DraftContent: draftText("Scheduled replacement")}
	edited := decode[wire.DraftWritten](t)(f.m.EditDraftConsented(t.Context(), f.login, req))
	assert.Equal(t, "scheduled", edited.Draft.State)
	got, err := f.login.Slack.DraftInfo(t.Context(), d.ID)
	require.NoError(t, err)
	assert.Equal(t, d.Scheduled, got.Draft.Scheduled)
	assert.JSONEq(t, string(d.Destinations), string(got.Draft.Destinations))
	again := decode[wire.DraftWritten](t)(f.m.EditDraftConsented(t.Context(), f.login, req))
	assert.Equal(t, edited, again)
	assert.Len(t, f.srv.RequestsFor("drafts.update"), 1)
	cancel := wire.DraftTarget{AttemptID: "scheduled-cancel-1", ID: d.ID, Version: edited.Draft.Version}
	deleted := decode[wire.DraftDeleted](t)(f.m.DeleteDraftConsented(t.Context(), f.login, cancel))
	assert.Equal(t, d.ID, deleted.ID)
	got, err = f.login.Slack.DraftInfo(t.Context(), d.ID)
	require.NoError(t, err)
	assert.True(t, got.Draft.Deleted)
	assert.False(t, got.Draft.Sent)
	assert.Empty(t, f.srv.RequestsFor("chat.postMessage"))
}

func TestDraftConcurrentChangeAfterRead(t *testing.T) {
	for _, op := range []string{"drafts.update", "drafts.delete"} {
		for _, scheduled := range []bool{false, true} {
			t.Run(op+map[bool]string{false: "-edit", true: "-schedule"}[scheduled], func(t *testing.T) {
				f := newFixture(t)
				human := f.humanDraft("C1")
				expected := human.Version
				f.srv.Inject(op, fakeslack.Before(func() {
					human.Version = ""
					if scheduled {
						human.Scheduled = 1900000000
					}
					human = f.ws.PutDraft(human)
				}))
				var err error
				if op == "drafts.update" {
					_, err = f.m.EditDraft(t.Context(), f.login, wire.DraftEditRequest{AttemptID: "race-edit-1", ID: human.ID, Version: expected, DraftContent: draftText("overwrite")})
				} else {
					_, err = f.m.DeleteDraft(t.Context(), f.login, wire.DraftTarget{AttemptID: "race-delete-1", ID: human.ID, Version: expected})
				}
				assert.Equal(t, failure.Conflict, failed(t, err).Class)
				got, err := f.login.Slack.DraftInfo(t.Context(), human.ID)
				require.NoError(t, err)
				assert.JSONEq(t, string(human.Blocks), string(got.Draft.Blocks))
				assert.Equal(t, human.Scheduled, got.Draft.Scheduled)
				assert.False(t, got.Draft.Deleted)
				assert.Equal(t, human.Version, got.Draft.Version)
			})
		}
	}
}
