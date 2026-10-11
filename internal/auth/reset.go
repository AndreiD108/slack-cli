package auth

import (
	"context"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// ResetConsent replaces only the verifier of the session the human selected.
func (m *Manager) ResetConsent(ctx context.Context, name string, generation uint64, verifier ConsentVerifier) (Summary, uint64, error) {
	return m.change(ctx, name, func(_ *Registry, l *Login) error {
		if l.Generation != generation {
			return failure.New(failure.Conflict, "the login changed while choosing a consent code; nothing was stored", "rerun slack-cli auth reset-consent for the selected login")
		}
		l.Consent = verifier
		return nil
	})
}
