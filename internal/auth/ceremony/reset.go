package ceremony

import (
	"context"
	"crypto/rand"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

// ResetConsent prompts the human for a new verifier without renewing Slack credentials.
func ResetConsent(ctx context.Context, opts Options, name string) (auth.Summary, error) {
	reg, err := opts.Manager.Load(ctx)
	if err != nil {
		return auth.Summary{}, err
	}
	l, err := reg.Resolve(name)
	if err != nil {
		return auth.Summary{}, err
	}
	opts.Prompt.Say(fmt.Sprintf("Reset consent for login %q: workspace %s, account %s (%s).\n", l.Name, l.Workspace, l.UserName, l.UserID))
	code, err := consentCode(ctx, opts, l.Name)
	if err != nil {
		return auth.Summary{}, err
	}
	verifier, err := auth.NewConsentVerifier(rand.Reader, code)
	if err != nil {
		return auth.Summary{}, failure.New(failure.Usage, "the consent code is empty; nothing was stored", "run slack-cli auth reset-consent and enter a non-empty code")
	}
	summary, _, err := opts.Manager.ResetConsent(ctx, l.Name, l.Generation, verifier)
	return summary, err
}
