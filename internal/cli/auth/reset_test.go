package auth_test

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
)

type resetPrompt struct{ answers []string }

func (p *resetPrompt) Secret(context.Context, string) (string, error) {
	if len(p.answers) == 0 {
		return "", context.Canceled
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	return a, nil
}
func (p *resetPrompt) Line(context.Context, string) (string, error) { return "", context.Canceled }
func (p *resetPrompt) Select(context.Context, string, string, []string) (int, error) {
	return 0, context.Canceled
}
func (p *resetPrompt) Say(string) {}

func TestHumanResetConsent(t *testing.T) {
	e := newEnv(t)
	e.put("acme", "T1", "U1")
	before, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	p := &resetPrompt{answers: []string{"replacement-code", "replacement-code"}}
	e.terminal = func() (ceremony.Prompter, error) { return p, nil }
	result := e.run("auth", "reset-consent")
	require.Equal(t, 0, result.code, result.stderr)
	after, err := e.manager.Load(t.Context())
	require.NoError(t, err)
	require.NoError(t, authreg.VerifyConsent(after.Find("acme"), "replacement-code"))
	require.Error(t, authreg.VerifyConsent(after.Find("acme"), "code-acme"))
	assert.Equal(t, before.Find("acme").Generation, after.Find("acme").Generation)
	assert.NotContains(t, result.stdout, "replacement-code")
	assert.NotContains(t, result.stderr, "replacement-code")
}

func TestHumanResetRefusalLeavesRegistry(t *testing.T) {
	for _, answers := range [][]string{{"one", "two"}, {"", ""}, nil} {
		t.Run("refused", func(t *testing.T) {
			e := newEnv(t)
			e.put("acme", "T1", "U1")
			before, err := e.manager.Load(t.Context())
			require.NoError(t, err)
			e.terminal = func() (ceremony.Prompter, error) { return &resetPrompt{answers: answers}, nil }
			result := e.run("auth", "reset-consent")
			require.NotZero(t, result.code)
			after, err := e.manager.Load(t.Context())
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
	e := newEnv(t)
	e.put("acme", "T1", "U1")
	assert.NotZero(t, e.run("auth", "reset-consent").code, "no terminal refuses reset")
	assert.NotZero(t, e.run("auth", "reset-consent", "--consent-code", "not-accepted").code)
}
