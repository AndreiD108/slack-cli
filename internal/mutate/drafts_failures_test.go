package mutate

import (
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestDraftFailureRetainsPrivateUploadProgress(t *testing.T) {
	for _, tc := range []struct {
		method, stage string
		fault         fakeslack.Fault
		state         attempts.AttemptState
	}{
		{"files.upload_bytes", "allocated", fakeslack.Status(500), attempts.AttemptFailed},
		{"files.completeUploadExternal", "uploaded", fakeslack.Reset(), attempts.AttemptUncertain},
		{"drafts.create", "completed", fakeslack.Reset(), attempts.AttemptUncertain},
		{"drafts.create", "completed", fakeslack.SlackError("attached_draft_exists"), attempts.AttemptFailed},
	} {
		t.Run(tc.method+"-"+string(tc.state), func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(t.TempDir(), "private.txt")
			require.NoError(t, os.WriteFile(path, []byte("private file"), 0o600))
			req := wire.DraftCreateRequest{AttemptID: "draft-failed-file", Conversation: "C1", DraftContent: wire.DraftContent{Files: []string{path}}}
			if tc.method == "files.upload_bytes" {
				f.srv.HandleRaw("/upload/v1/", tc.method, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
			} else {
				f.srv.Inject(tc.method, tc.fault)
			}
			_, err := f.m.CreateDraft(t.Context(), f.login, req)
			fail := failed(t, err)
			a := f.attempt(req.AttemptID)
			assert.Equal(t, tc.state, a.State)
			require.Len(t, a.Uploads, 1)
			assert.Equal(t, tc.stage, a.Uploads[0].Stage)
			assert.Contains(t, fail.Details, "uploads")
			before := len(f.srv.Requests())
			require.NoError(t, os.Remove(path))
			_, err = f.m.CreateDraft(t.Context(), f.login, req)
			assert.Equal(t, fail.Class, failed(t, err).Class)
			assert.Len(t, f.srv.Requests(), before, "failed/uncertain attempts never retry Slack or file bytes")
			assert.Empty(t, f.srv.RequestsFor("chat.postMessage"))
		})
	}
}

func TestDraftIncompletePrivateCompletionStopsBeforeCreate(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(t.TempDir(), "note.txt")
	require.NoError(t, os.WriteFile(path, []byte("private"), 0o600))
	f.ws.ShareOnly(1)
	_, err := f.m.CreateDraft(t.Context(), f.login, wire.DraftCreateRequest{AttemptID: "partial-complete", Conversation: "C1", DraftContent: wire.DraftContent{Files: []string{path, path}}})
	assert.Equal(t, failure.Remote, failed(t, err).Class)
	a := f.attempt("partial-complete")
	require.Len(t, a.Uploads, 2)
	assert.Equal(t, "completed", a.Uploads[0].Stage)
	assert.Equal(t, "uploaded", a.Uploads[1].Stage)
	assert.Empty(t, f.srv.RequestsFor("drafts.create"))
}

func TestDraftReadBackMismatchAndAmbiguity(t *testing.T) {
	for _, tc := range []struct {
		name  string
		fault fakeslack.Fault
		class failure.Class
		state attempts.AttemptState
	}{
		{"unread", fakeslack.Reset(), failure.Remote, attempts.AttemptUncertain},
		{"wrong-owner", fakeslack.Before(func() {}), failure.Conflict, attempts.AttemptUncertain},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			if tc.name == "wrong-owner" {
				f.srv.Reply("drafts.info", []byte(`{"ok":true,"draft":{"id":"Df00000001","team_id":"TOTHER","user_id":"UOTHER","last_updated_ts":"1700000000.000001"}}`))
			} else {
				f.srv.Inject("drafts.info", tc.fault)
			}
			_, err := f.m.CreateDraft(t.Context(), f.login, wire.DraftCreateRequest{AttemptID: "draft-check-fail", Conversation: "C1", DraftContent: draftText("text")})
			fail := failed(t, err)
			assert.Equal(t, failure.Remote, fail.Class)
			assert.Equal(t, tc.state, f.attempt("draft-check-fail").State)
			assert.Equal(t, "uncertain", fail.Details[wire.DetailAttemptState])
			assert.Empty(t, f.eventKinds())
		})
	}
}
