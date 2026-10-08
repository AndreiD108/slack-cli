package consent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

type fakeVerifier struct {
	login, code string
	calls       int
	err         error
}

func (f *fakeVerifier) Verify(_ context.Context, login, code string) error {
	f.calls++
	f.login, f.code = login, code
	return f.err
}

type bodyProbe struct{ read bool }

func (b *bodyProbe) Read([]byte) (int, error) {
	b.read = true
	return 0, nil
}

func serve(v Verifier, code string) (*httptest.ResponseRecorder, *bodyProbe, bool) {
	reached := false
	h := Require(v, func(r *http.Request) string { return r.PathValue("login") },
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached = true }))
	mux := http.NewServeMux()
	mux.Handle("POST /v1/logins/{login}/send", h)
	body := &bodyProbe{}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/logins/work/send", body)
	if code != "" {
		req.Header.Set(Header, code)
	}
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec, body, reached
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) wire.ErrorBody {
	t.Helper()
	var env wire.ErrorEnvelope
	require.NoError(t, json.NewDecoder(strings.NewReader(rec.Body.String())).Decode(&env))
	return env.Error
}

func TestRequireRejectsMissingCode(t *testing.T) {
	v := &fakeVerifier{}
	rec, body, reached := serve(v, "")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, failure.Consent, decode(t, rec).Class)
	assert.Zero(t, v.calls)
	assert.False(t, reached)
	assert.False(t, body.read)
}

func TestRequireRejectsWrongCode(t *testing.T) {
	v := &fakeVerifier{err: failure.New(failure.Consent, "consent code does not match", "ask the human again")}
	rec, body, reached := serve(v, "nope")
	assert.Equal(t, http.StatusForbidden, rec.Code)
	assert.Equal(t, "consent code does not match", decode(t, rec).Message)
	assert.Equal(t, "work", v.login)
	assert.Equal(t, "nope", v.code)
	assert.False(t, reached)
	assert.False(t, body.read, "verification happens before the body is read")
}

func TestRequirePassesVerifiedRequest(t *testing.T) {
	v := &fakeVerifier{}
	rec, _, reached := serve(v, "secret words")
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.True(t, reached)
	assert.Equal(t, "secret words", v.code)
}
