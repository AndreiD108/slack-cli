// Package consent gates daemon routes that change Slack: each request must
// carry the human's consent code, verified for its login before the route
// reads the body or opens credentials.
package consent

import (
	"context"
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Header carries the consent code from the CLI to the daemon.
const Header = "X-Consent-Code"

// Verifier checks a consent code against a login's stored verifier. It
// returns a failure.Error, of class consent when the code does not match.
type Verifier interface {
	Verify(ctx context.Context, login, code string) error
}

// Code returns the request's consent code, or "" when absent.
func Code(r *http.Request) string {
	return r.Header.Get(Header)
}

// Require wraps a mutation route. loginOf names the login the request acts
// for, from the path or headers, never the body. The code authorizes this
// request only.
func Require(v Verifier, loginOf func(*http.Request) string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		code := Code(r)
		if code == "" {
			wire.WriteError(w, failure.New(failure.Consent, "this request requires authorization and carries no consent code",
				"ask the human for the consent code, then rerun with --consent-code <code>"))
			return
		}
		if err := v.Verify(r.Context(), loginOf(r), code); err != nil {
			wire.WriteError(w, err)
			return
		}
		next.ServeHTTP(w, r)
	})
}
