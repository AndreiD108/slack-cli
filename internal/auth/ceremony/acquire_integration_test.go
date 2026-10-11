//go:build integration

package ceremony_test

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
)

type (
	answer struct {
		secret bool
		value  string
	}
	checkedPrompt struct {
		t          *testing.T
		answers    []answer
		said       string
		beforeLine func()
		selection  int
		selectErr  error
	}
)

func (p *checkedPrompt) read(secret bool) (string, error) {
	if len(p.answers) == 0 {
		return "", context.Canceled
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	require.Equal(p.t, a.secret, secret, "cookie and consent input must stay hidden")
	return a.value, nil
}
func (p *checkedPrompt) Secret(context.Context, string) (string, error) { return p.read(true) }
func (p *checkedPrompt) Line(context.Context, string) (string, error) {
	if p.beforeLine != nil {
		p.beforeLine()
	}
	return p.read(false)
}

func (p *checkedPrompt) Select(context.Context, string, string, []string) (int, error) {
	return p.selection, p.selectErr
}
func (p *checkedPrompt) Say(s string) { p.said += s }

func TestManualRetryAndConfirmationBeforeCommit(t *testing.T) {
	srv, m, opts := setup(t)
	p := &checkedPrompt{t: t, answers: []answer{{true, "bad"}, {true, "xoxd-rejected-fixture-session"}, {true, xoxd}, {false, "yes"}, {true, "code"}, {true, "code"}}}
	p.beforeLine = func() { reg, err := m.Load(t.Context()); require.NoError(t, err); assert.Empty(t, reg.Logins) }
	opts.Prompt, opts.HistoryDays = p, 90
	_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	require.NoError(t, err)
	assert.Empty(t, p.answers)
	assert.Len(t, srv.RequestsFor("ssb/redirect"), 2)
	assert.Len(t, srv.RequestsFor("auth.test"), 1)
	assert.NotContains(t, p.said, xoxd)
	assert.NotContains(t, p.said, xoxc)
}

func TestGuidedCaptureDoesNotFallBackToManual(t *testing.T) {
	for _, mode := range []string{"captured", "unavailable", "rejected"} {
		t.Run(mode, func(t *testing.T) {
			_, m, opts := setup(t)
			p := &checkedPrompt{t: t, answers: []answer{{false, "yes"}, {true, "code"}, {true, "code"}}}
			if mode != "captured" {
				p.answers = append([]answer{{true, xoxd}}, p.answers...)
			}
			calls := 0
			opts.Browser = func(context.Context, string) (string, error) {
				calls++
				switch mode {
				case "unavailable":
					return "", errors.New("browser unavailable")
				case "rejected":
					return "xoxd-rejected-fixture-session", nil
				}
				return xoxd, nil
			}
			opts.Prompt, opts.HistoryDays = p, 90
			_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
			if mode != "captured" {
				require.Error(t, err)
				assert.Equal(t, failure.Auth, failure.From(err).Class)
				assert.Len(t, p.answers, 4, "guided failure must not request a cookie")
				reg, loadErr := m.Load(t.Context())
				require.NoError(t, loadErr)
				assert.Empty(t, reg.Logins)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, 1, calls, "never repeat automated sign-in")
			assert.Empty(t, p.answers)
			reg, err := m.Load(t.Context())
			require.NoError(t, err)
			require.NoError(t, auth.VerifyConsent(&reg.Logins[0], "code"))
		})
	}
}

func TestLoginChoice(t *testing.T) {
	for _, choice := range []string{"browser", "cookie", "cancel"} {
		t.Run(choice, func(t *testing.T) {
			_, m, opts := setup(t)
			p := &checkedPrompt{t: t}
			if choice == "cancel" {
				p.selectErr = context.Canceled
			} else {
				if choice == "cookie" {
					p.selection = 1
					p.answers = append(p.answers, answer{true, xoxd})
				}
				p.answers = append(p.answers, answer{false, "yes"}, answer{true, "code"}, answer{true, "code"})
			}
			calls := 0
			opts.Browser = func(context.Context, string) (string, error) { calls++; return xoxd, nil }
			opts.Prompt, opts.HistoryDays = p, 90
			_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
			reg, loadErr := m.Load(t.Context())
			require.NoError(t, loadErr)
			if choice == "cancel" {
				require.ErrorIs(t, err, context.Canceled)
				assert.Empty(t, reg.Logins)
			} else {
				require.NoError(t, err)
				require.Len(t, reg.Logins, 1)
				assert.Empty(t, p.answers)
			}
			if choice == "browser" {
				assert.Equal(t, 1, calls)
			} else {
				assert.Zero(t, calls)
			}
		})
	}
}

func TestFailedRenewalLeavesWorkingLogin(t *testing.T) {
	for _, mode := range []string{"declined", "network", "cookie"} {
		t.Run(mode, func(t *testing.T) {
			srv, m, opts := setup(t)
			opts.Preset = &ceremony.Preset{XOXD: xoxd, Consent: "original-code"}
			_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
			require.NoError(t, err)
			before, err := m.Load(t.Context())
			require.NoError(t, err)
			opts.Preset = nil
			p := &checkedPrompt{t: t, answers: []answer{{true, xoxd}, {false, "no"}}}
			if mode == "network" {
				srv.Inject("ssb/redirect", fakeslack.Status(503))
			}
			if mode == "cookie" {
				p.answers = []answer{{true, "xoxd-rejected-fixture-session"}}
			}
			opts.Prompt = p
			_, err = ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
			require.Error(t, err)
			if mode == "declined" {
				assert.Equal(t, failure.Canceled, failure.From(err).Class)
			}
			after, e := m.Load(t.Context())
			require.NoError(t, e)
			assert.Equal(t, before, after)
			assert.NotContains(t, p.said, xoxd)
			assert.NotContains(t, err.Error(), xoxd)
		})
	}
}
