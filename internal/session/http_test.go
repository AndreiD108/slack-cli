package session

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// watchedBody records whether a handler read the request body.
type watchedBody struct {
	strings.Reader
	read bool
}

func (b *watchedBody) Read(p []byte) (int, error) {
	b.read = true
	return b.Reader.Read(p)
}

func (b *watchedBody) Close() error { return nil }

func TestConsentedVerifiesBeforeTheBodyAndPinsTheSession(t *testing.T) {
	m, am, _ := setup(t)
	put(t, am, "acme", "T1")
	put(t, am, "acme", "T1")
	reload(t, m)

	type call struct {
		login string
		scope store.Scope
	}
	var calls []call
	h := m.Consented(func(w http.ResponseWriter, r *http.Request, rt *Runtime, scope store.Scope) {
		calls = append(calls, call{rt.Name(), scope})
		w.WriteHeader(http.StatusNoContent)
	})
	serve := func(login, code string) (*httptest.ResponseRecorder, *watchedBody) {
		body := &watchedBody{Reader: *strings.NewReader(`{"attempt_id":"x"}`)}
		r := httptest.NewRequest(http.MethodPost, wire.PathMessageSend, body)
		if login != "" {
			r.Header.Set(wire.HeaderLogin, login)
		}
		if code != "" {
			r.Header.Set(consent.Header, code)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w, body
	}
	class := func(w *httptest.ResponseRecorder) string {
		var env wire.ErrorEnvelope
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env), w.Body.String())
		return string(env.Error.Class)
	}

	for _, c := range []struct{ login, code, class string }{
		{"acme", "", "consent"},
		{"acme", "no", "consent"},
		{"nope", "yes", "not_found"},
	} {
		w, body := serve(c.login, c.code)
		assert.Equal(t, c.class, class(w), c)
		assert.False(t, body.read, "refused before the body is read: %+v", c)
	}
	require.Empty(t, calls)

	w, _ := serve("", "yes")
	require.Equal(t, http.StatusNoContent, w.Code)
	require.Len(t, calls, 1)
	assert.Equal(t, "acme", calls[0].login, "the active login")
	assert.Equal(t, store.Scope{TeamID: "T1", Generation: 2}, calls[0].scope, "the verified session's generation")
}
