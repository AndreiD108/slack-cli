package mutate

import (
	"encoding/json"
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
	"github.com/AndreiD108/slack-cli/internal/store"
)

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	return p
}

func methods(reqs []fakeslack.Request) []string {
	out := make([]string, len(reqs))
	for i, r := range reqs {
		out[i] = r.Method
	}
	return out
}

func TestSendWithFilesSharesOneMessage(t *testing.T) {
	f := newFixture(t)
	f.ws.DelayShares(2)
	a, b := writeFile(t, "notes.txt", "hello file"), writeFile(t, "data.csv", "x,y\n1,2\n")
	reply := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{
		AttemptID: "attempt-files", Conversation: "#general", Text: "two files", Files: []string{a, b}, FileTitles: []string{"Notes"},
	}))
	require.Len(t, reply.Files, 2)
	assert.Equal(t, []string{
		"files.getUploadURLExternal", "files.upload_bytes", "files.getUploadURLExternal", "files.upload_bytes",
		"files.completeUploadExternal", "files.info", "files.info", "files.info", "conversations.history",
	}, methods(f.srv.Requests()), "bytes go up before the share; the check waits for the share")
	assert.Equal(t, 2, f.waits)

	up := f.srv.RequestsFor("files.getUploadURLExternal")[0]
	assert.Equal(t, "notes.txt", up.Form.Get("filename"))
	assert.Equal(t, "10", up.Form.Get("length"))
	assert.Equal(t, "Bearer "+xoxc, f.srv.RequestsFor("files.upload_bytes")[0].Auth)
	done := f.srv.RequestsFor("files.completeUploadExternal")[0]
	assert.Equal(t, "C1", done.Form.Get("channel_id"))
	assert.Equal(t, "two files", done.Form.Get("initial_comment"))
	assert.False(t, done.Form.Has("thread_ts"))
	assert.JSONEq(t, `[{"id":"`+reply.Files[0]+`","title":"Notes"},{"id":"`+reply.Files[1]+`"}]`, done.Form.Get("files"))

	m, ok := f.message("C1", reply.TS)
	require.True(t, ok, "applied before any websocket event")
	assert.Equal(t, "two files", m.Text)
	shares, err := f.st.FileShares(t.Context(), team, reply.Files[0])
	require.NoError(t, err)
	assert.Equal(t, "Notes", shares[0].File.Title)
	assert.Contains(t, shares[0].DownloadURL, "/download/notes.txt")

	var target struct {
		Files []map[string]any `json:"files"`
	}
	require.NoError(t, json.Unmarshal(f.attempt("attempt-files").Target, &target))
	assert.Equal(t, []map[string]any{{"path": a, "title": "Notes"}, {"path": b}}, target.Files,
		"the target holds what was asked, not the file's content")
}

func TestReplyWithFile(t *testing.T) {
	f := newFixture(t)
	parent := f.seed("C1", peer, "send the log", "", true)
	reply := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, wire.MessageSendRequest{
		AttemptID: "attempt-file-reply", Conversation: "C1", ThreadTS: parent, Files: []string{writeFile(t, "app.log", "line")},
	}))
	assert.Equal(t, parent, reply.ThreadTS)
	assert.Equal(t, parent, f.srv.RequestsFor("files.completeUploadExternal")[0].Form.Get("thread_ts"))
	m, ok := f.message("C1", reply.TS)
	require.True(t, ok)
	assert.Equal(t, parent, m.ThreadTS)
}

func TestFileProblemsFailBeforeSlack(t *testing.T) {
	f := newFixture(t)
	f.m.UploadLimit = 4
	file := writeFile(t, "a.txt", "abc")
	for name, req := range map[string]wire.MessageSendRequest{
		"blocks":     {Files: []string{file}, Blocks: json.RawMessage(`[{"type":"divider"}]`)},
		"broadcast":  {Files: []string{file}, ThreadTS: "1700000000.000001", Broadcast: true},
		"relative":   {Files: []string{"a.txt"}},
		"missing":    {Files: []string{filepath.Join(t.TempDir(), "gone.txt")}},
		"directory":  {Files: []string{t.TempDir()}},
		"empty":      {Files: []string{writeFile(t, "empty.txt", "")}},
		"too large":  {Files: []string{writeFile(t, "big.txt", "12345")}},
		"titles":     {Files: []string{file}, FileTitles: []string{"one", "two"}},
		"title only": {Text: "x", FileTitles: []string{"one"}},
	} {
		t.Run(name, func(t *testing.T) {
			req.AttemptID, req.Conversation = "attempt-bad-file", "C1"
			_, err := f.m.Send(t.Context(), f.login, req)
			assert.Equal(t, failure.Usage, failed(t, err).Class)
			assert.Empty(t, f.srv.Requests())
			_, err = attempts.Get(f.st, t.Context(), "attempt-bad-file")
			assert.ErrorIs(t, err, store.ErrNotFound)
		})
	}
}

func TestUploadFailuresBeforeTheShareSendNothing(t *testing.T) {
	f := newFixture(t)
	f.srv.Inject("files.getUploadURLExternal", fakeslack.SlackError("not_allowed_token_type"))
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-no-ticket", Conversation: "C1", Files: []string{writeFile(t, "a.txt", "abc")}})
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, "not_allowed_token_type", fe.Details["slack_error"])
	assert.Equal(t, attempts.AttemptFailed, f.attempt("attempt-no-ticket").State)
	assert.Empty(t, f.srv.RequestsFor("files.completeUploadExternal"))
}

func TestLostShareReplyIsUncertain(t *testing.T) {
	f := newFixture(t)
	f.srv.Inject("files.completeUploadExternal", fakeslack.Status(http.StatusBadGateway))
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-lost-share", Conversation: "C1", Files: []string{writeFile(t, "a.txt", "abc")}})
	fe := failed(t, err)
	assert.Equal(t, string(attempts.AttemptUncertain), fe.Details[wire.DetailAttemptState])
	assert.Equal(t, attempts.AttemptUncertain, f.attempt("attempt-lost-share").State)
}

func TestShareNeverSeenIsUncertain(t *testing.T) {
	f := newFixture(t)
	f.ws.DelayShares(100)
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-no-share", Conversation: "C1", Files: []string{writeFile(t, "a.txt", "abc")}})
	fe := failed(t, err)
	assert.Equal(t, failure.Remote, fe.Class)
	assert.Equal(t, attempts.AttemptUncertain, f.attempt("attempt-no-share").State)
	assert.Len(t, f.srv.RequestsFor("files.info"), shareChecks)
}

func TestFileSendReplayAndOtherFiles(t *testing.T) {
	f := newFixture(t)
	file := writeFile(t, "a.txt", "abc")
	req := wire.MessageSendRequest{AttemptID: "attempt-file-replay", Conversation: "C1", Text: "once", Files: []string{file}}
	first := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	n := len(f.srv.Requests())
	again := decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	assert.Equal(t, first, again)
	assert.Len(t, f.srv.Requests(), n, "a replay sends nothing")

	require.NoError(t, os.WriteFile(file, []byte("longer content"), 0o600))
	again = decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	assert.Equal(t, first, again, "a changed source file does not change the recorded write")
	require.NoError(t, os.Remove(file))
	again = decode[wire.MessageWritten](t)(f.m.Send(t.Context(), f.login, req))
	assert.Equal(t, first, again, "a deleted source file does not block the replay")
	assert.Len(t, f.srv.Requests(), n)

	req.Files = []string{writeFile(t, "b.txt", "other")}
	_, err := f.m.Send(t.Context(), f.login, req)
	assert.Equal(t, failure.Usage, failed(t, err).Class)
	assert.Len(t, f.srv.Requests(), n)
}

func TestFileSendLocalPendingRecoversWithoutTheSource(t *testing.T) {
	f := newFixture(t)
	f.srv.Inject("files.completeUploadExternal", fakeslack.Before(func() {
		// A re-login rebinds the archive while Slack shares the files.
		require.NoError(t, f.st.Bind(t.Context(), store.Binding{TeamID: team, Host: host, Login: "a", UserID: self, Generation: 2}))
	}))
	file := writeFile(t, "a.txt", "abc")
	req := wire.MessageSendRequest{AttemptID: "attempt-file-local", Conversation: "C1", Text: "pending", Files: []string{file}}
	reply, err := f.m.Send(t.Context(), f.login, req)
	require.NoError(t, err)
	raw, err := json.Marshal(reply)
	require.NoError(t, err)
	var got wire.MessageWritten
	require.NoError(t, json.Unmarshal(raw, &got))
	assert.Contains(t, string(raw), wire.FieldLocalPending)
	_, stored := f.message("C1", got.TS)
	assert.False(t, stored)

	require.NoError(t, os.Remove(file))
	n := len(f.srv.Requests())
	relogged := f.login
	relogged.Scope.Generation = 2
	again, err := f.m.Send(t.Context(), relogged, req)
	require.NoError(t, err)
	assert.NotContains(t, string(again.(json.RawMessage)), wire.FieldLocalPending, "the replay applied the stored events")
	_, stored = f.message("C1", got.TS)
	assert.True(t, stored)
	assert.Len(t, f.srv.Requests(), n, "recovery never uploads again")
}

func TestShareMissingAnUploadedFileIsAConflict(t *testing.T) {
	f := newFixture(t)
	f.ws.ShareOnly(1)
	a, b := writeFile(t, "a.txt", "abc"), writeFile(t, "b.txt", "def")
	_, err := f.m.Send(t.Context(), f.login, wire.MessageSendRequest{AttemptID: "attempt-partial", Conversation: "C1", Text: "two", Files: []string{a, b}})
	fe := failed(t, err)
	assert.Equal(t, failure.Conflict, fe.Class)
	assert.Len(t, fe.Details["observed"].(map[string]any)["files"], 1)
	assert.Equal(t, attempts.AttemptFailed, f.attempt("attempt-partial").State)
}
