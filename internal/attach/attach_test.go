package attach

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

const (
	team = "T0ATT"
	self = "U0SELF"
	xoxc = "xoxc-1111-2222-3333-att"
	xoxd = "xoxd-Att/Cookie=="
)

type creds struct{}

func (creds) Session(context.Context) (slackapi.Session, error) {
	return slackapi.Session{XOXC: xoxc, XOXD: xoxd, Generation: 1}, nil
}

// env is a fake workspace with #general (C1) holding one shared file, and
// a store whose copy of that message references it.
type env struct {
	ws    *fakeslack.Workspace
	srv   *fakeslack.Server
	st    *store.Store
	login Login
	file  slackapi.FileObject
	body  string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	return newEnvWith(t, "plain bytes\n")
}

func newEnvWith(t *testing.T, body string) *env {
	t.Helper()
	ws := fakeslack.NewWorkspace(team, self)
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	srv.ServeWorkspace(ws)
	srv.ServeFiles(ws)
	srv.Reply("auth.test", []byte(`{"ok":true,"user_id":"U0SELF","team_id":"T0ATT"}`))
	ws.AddConversation(fakeslack.SimConversation{ID: "C1", Name: "general", Kind: "channel", Member: true})
	c := slackapi.New(slackapi.Options{Credentials: creds{}, BaseURL: srv.URL, Interval: time.Millisecond, MaxAttempts: 1})
	e := &env{ws: ws, srv: srv, body: body, login: Login{Name: "a", Workspace: "att.slack.com", TeamID: team, Slack: c}}

	src := filepath.Join(t.TempDir(), "report.txt")
	require.NoError(t, os.WriteFile(src, []byte(e.body), 0o600))
	files, err := Prepare([]string{src}, nil, 1<<20)
	require.NoError(t, err)
	ids, _, err := Share(t.Context(), c, files, Destination{Channel: "C1", Comment: "the report"})
	require.NoError(t, err)
	e.file, err = c.FileInfo(t.Context(), ids[0])
	require.NoError(t, err)

	st, err := store.Open(t.Context(), store.Options{Dir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Bind(t.Context(), store.Binding{TeamID: team, Host: "att.slack.com", Login: "a", UserID: self, Generation: 1}))
	raw, err := json.Marshal([]map[string]any{{"id": e.file.ID, "url_private_download": e.file.URLPrivateDownload}})
	require.NoError(t, err)
	require.NoError(t, st.WriteTeam(t.Context(), store.Scope{TeamID: team, Generation: 1}, func(tx *store.TeamTx) error {
		if err := tx.UpsertConversation(store.Conversation{ID: "C1", Kind: store.KindChannel, Name: "general", Joined: true}); err != nil {
			return err
		}
		_, err := tx.WriteMessage(store.Message{Conversation: "C1", TS: "1700000000.000001", ThreadTS: "1700000000.000001", User: self, Files: raw},
			nil, []store.File{{ID: e.file.ID, Name: e.file.Name, Title: e.file.Title, Mimetype: e.file.Mimetype, Size: e.file.Size, URLPrivate: e.file.URLPrivate}})
		return err
	}))
	e.st = st
	return e
}

func entries(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	require.NoError(t, err)
	var names []string
	for _, d := range des {
		names = append(names, d.Name())
	}
	return names
}

func classOf(t *testing.T, err error) failure.Class {
	t.Helper()
	fe, ok := err.(*failure.Error) //nolint:errorlint // attach returns failures unwrapped
	require.True(t, ok, "%v", err)
	return fe.Class
}

func TestFetchToDirectoryAndFile(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	got, err := Fetch(t.Context(), e.st, e.login, e.file.ID, dir)
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(dir, "report.txt"), got.Path, "a directory gets the Slack name")
	assert.Equal(t, int64(len(e.body)), got.Bytes)
	assert.Equal(t, "C1", got.Messages[0].Conversation)
	b, err := os.ReadFile(got.Path)
	require.NoError(t, err)
	assert.Equal(t, e.body, string(b))
	assert.Equal(t, []string{"report.txt"}, entries(t, dir), "no temp file left")

	dl := e.srv.RequestsFor("files.download")
	require.Len(t, dl, 1)
	assert.Equal(t, "Bearer "+xoxc, dl[0].Auth)
	assert.Contains(t, dl[0].Cookie, "d=")

	named := filepath.Join(dir, "copy.bin")
	got, err = Fetch(t.Context(), e.st, e.login, e.file.ID, named)
	require.NoError(t, err)
	assert.Equal(t, named, got.Path)

	_, err = Fetch(t.Context(), e.st, e.login, e.file.ID, named)
	assert.Equal(t, failure.Conflict, classOf(t, err), "an existing file is never replaced")
	_, err = Fetch(t.Context(), e.st, e.login, e.file.ID, dir)
	assert.Equal(t, failure.Conflict, classOf(t, err))
}

func TestFetchRefusals(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	for name, tc := range map[string]struct {
		id, out string
		class   failure.Class
	}{
		"bad id":       {"report.txt", dir, failure.Usage},
		"unknown id":   {"F9999999", dir, failure.NotFound},
		"relative out": {e.file.ID, "out.txt", failure.Usage},
		"no parent":    {e.file.ID, filepath.Join(dir, "missing", "out.txt"), failure.Usage},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Fetch(t.Context(), e.st, e.login, tc.id, tc.out)
			assert.Equal(t, tc.class, classOf(t, err))
		})
	}
	assert.Empty(t, e.srv.RequestsFor("files.download"))
	assert.Empty(t, entries(t, dir))
}

func TestSignInPageIsNeverSaved(t *testing.T) {
	for _, fault := range []string{fakeslack.DownloadLoginPage, fakeslack.DownloadRedirect} {
		t.Run(fault, func(t *testing.T) {
			e := newEnv(t)
			e.ws.BreakDownloads(fault)
			dir := t.TempDir()
			_, err := Fetch(t.Context(), e.st, e.login, e.file.ID, dir)
			assert.Equal(t, failure.NotFound, classOf(t, err), "the session works, so the file is out of reach")
			assert.Empty(t, entries(t, dir), "temp file removed")
			assert.Len(t, e.srv.RequestsFor("auth.test"), 1)

			e.srv.Inject("auth.test", fakeslack.SlackError("invalid_auth"))
			_, err = Fetch(t.Context(), e.st, e.login, e.file.ID, dir)
			assert.Equal(t, failure.Auth, classOf(t, err), "a dead session is an expired login")
			assert.Empty(t, entries(t, dir))
		})
	}
}

func TestHTMLFileVersusSignInPage(t *testing.T) {
	e := newEnvWith(t, "<!DOCTYPE html><html><body>the report</body></html>\n")
	require.Contains(t, e.file.Mimetype, "text/html")
	dir := t.TempDir()
	got, err := Fetch(t.Context(), e.st, e.login, e.file.ID, filepath.Join(dir, "report.html"))
	require.NoError(t, err, "an HTML file of the right length is the file")
	b, err := os.ReadFile(got.Path)
	require.NoError(t, err)
	assert.Equal(t, e.body, string(b))

	e.ws.BreakDownloads(fakeslack.DownloadLoginPage)
	e.srv.Inject("auth.test", fakeslack.SlackError("invalid_auth"))
	_, err = Fetch(t.Context(), e.st, e.login, e.file.ID, filepath.Join(dir, "again.html"))
	assert.Equal(t, failure.Auth, classOf(t, err), "a sign-in page in place of an HTML file is still a sign-in page")
	assert.Equal(t, []string{"report.html"}, entries(t, dir))
}

func TestLoginPageDetection(t *testing.T) {
	for _, tc := range []struct {
		contentType, head, mimetype string
		size, written               int64
		want                        bool
	}{
		{"text/html; charset=utf-8", "<!DOCTYPE html>", "text/plain", 0, 15, true},
		{"application/octet-stream", "\n  <!doctype HTML><html>", "image/png", 0, 20, true},
		{"text/plain", "<html><body>", "text/plain", 0, 12, true},
		{"text/html", "<!DOCTYPE html>", "text/html", 0, 15, false},
		{"text/plain", "plain <html> later", "text/plain", 0, 18, false},
		{"image/png", "\x89PNG", "image/png", 0, 4, false},
		{"text/plain", "<html><body>", "text/plain", 12, 12, false},
		{"text/html", "<!DOCTYPE html>", "text/plain", 900, 15, true},
		{"text/html", "<!DOCTYPE html>", "text/html", 900, 15, true},
		{"text/html", "<!DOCTYPE html>", "text/html", 15, 15, false},
	} {
		got := loginPage(tc.contentType, []byte(tc.head), Target{Mimetype: tc.mimetype, Size: tc.size}, tc.written)
		assert.Equal(t, tc.want, got, "%+v", tc)
	}
}

func TestSafeName(t *testing.T) {
	assert.Equal(t, "a_b.txt", safeName("a/b.txt", "F1"))
	assert.Equal(t, "F1", safeName("..", "F1"))
	assert.Equal(t, "F1", safeName("", "F1"))
}

func TestFileHostRefusedWithoutBaseURL(t *testing.T) {
	c := slackapi.New(slackapi.Options{Credentials: creds{}})
	for _, u := range []string{"http://files.slack.com/x", "https://files.slack.com.evil.example/x", "https://evil.example/x", "https://files.slack.com:8443/x"} {
		_, err := c.Download(t.Context(), u, nil)
		require.Error(t, err, u)
		assert.Contains(t, err.Error(), "credentials are only sent to Slack", u)
	}
}
