package session

import (
	"context"
	"net/http"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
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
	rt.verifyMu.Lock()
	defer rt.verifyMu.Unlock()
	rt.mu.Lock()
	l := auth.Login{Name: rt.name, Workspace: rt.workspace, Consent: rt.consent}
	rt.mu.Unlock()
	if err := auth.VerifyConsent(&l, code); err != nil {
		select {
		case <-time.After(consentFailureDelay):
		case <-ctx.Done():
		}
		return err
	}
	return nil
}

// Route wraps a login-scoped endpoint: it resolves the request's login and
// replies with the failure when the login is unknown, inactive, or expired.
func (m *Manager) Route(next func(w http.ResponseWriter, r *http.Request, rt *Runtime)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, err := m.Login(LoginOf(r))
		if err != nil {
			wire.WriteError(w, err)
			return
		}
		next(w, r, rt)
	})
}
