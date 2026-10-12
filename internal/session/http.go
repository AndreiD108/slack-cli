package session

import (
	"context"
	"net/http"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// consentFailureDelay slows guessing: a wrong code holds the login's
// verification lock this long before the next attempt may run.
const consentFailureDelay = time.Second

// LoginOf names the login a request acts for from its header; "" is the
// active login. It never reads the body.
func LoginOf(r *http.Request) string { return r.Header.Get(wire.HeaderLogin) }

// Verify implements consent.Verifier against the login's stored verifier.
// An expired or unknown login fails before the code is checked.
func (m *Manager) Verify(ctx context.Context, login, code string) error {
	rt, err := m.Login(login)
	if err != nil {
		return err
	}
	_, err = rt.verify(ctx, code)
	return err
}

// verify checks code against the runtime's current verifier and returns the
// scope of the session that verifier belongs to.
func (r *Runtime) verify(ctx context.Context, code string) (store.Scope, error) {
	r.verifyMu.Lock()
	defer r.verifyMu.Unlock()
	r.mu.Lock()
	l := auth.Login{Name: r.name, Workspace: r.workspace, Consent: r.consent}
	scope := store.Scope{TeamID: r.teamID, Generation: r.session.Generation}
	r.mu.Unlock()
	if err := auth.VerifyConsent(&l, code); err != nil {
		select {
		case <-time.After(consentFailureDelay):
		case <-ctx.Done():
		}
		return store.Scope{}, err
	}
	return scope, nil
}

// Consented wraps a route that changes Slack. It resolves the request's
// login once, verifies the consent code against it before the body is read,
// and passes that runtime with the scope of the verified session; store
// writes under a later session then fail as stale.
func (m *Manager) Consented(next func(w http.ResponseWriter, r *http.Request, rt *Runtime, scope store.Scope)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, err := m.Login(LoginOf(r))
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		var scope store.Scope
		verified := verifierFunc(func(ctx context.Context, _, code string) error {
			scope, err = rt.verify(ctx, code)
			return err
		})
		consent.Require(verified, LoginOf, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next(w, r, rt, scope)
		})).ServeHTTP(w, r)
	})
}

type verifierFunc func(ctx context.Context, login, code string) error

func (f verifierFunc) Verify(ctx context.Context, login, code string) error {
	return f(ctx, login, code)
}

// Route wraps a login-scoped endpoint: it resolves the request's login and
// replies with the failure when the login is unknown, inactive, or expired.
func (m *Manager) Route(next func(w http.ResponseWriter, r *http.Request, rt *Runtime)) http.Handler {
	return route(m.Login, next)
}

// ReadRoute is Route for archive reads: it admits an expired login.
func (m *Manager) ReadRoute(next func(w http.ResponseWriter, r *http.Request, rt *Runtime)) http.Handler {
	return route(m.Reader, next)
}

func route(login func(string) (*Runtime, error), next func(w http.ResponseWriter, r *http.Request, rt *Runtime)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, err := login(LoginOf(r))
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		next(w, r, rt)
	})
}
