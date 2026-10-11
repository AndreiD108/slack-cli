//go:build integration

package ceremony_test

import (
	"context"
	"crypto/rand"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

const (
	xoxc = "xoxc-1111-2222-3333-ceremony"
	xoxd = "xoxd-Cere/mony+Cookie=="
	host = "acme-fixture.slack.com"
)

type prompter struct {
	answers []string
	asked   []string
	said    strings.Builder
}

func (p *prompter) Secret(_ context.Context, prompt string) (string, error) {
	p.asked = append(p.asked, prompt)
	if len(p.answers) == 0 {
		return "", fmt.Errorf("unexpected prompt %q", prompt)
	}
	a := p.answers[0]
	p.answers = p.answers[1:]
	return a, nil
}

func (p *prompter) Line(ctx context.Context, prompt string) (string, error) {
	return p.Secret(ctx, prompt)
}

func (p *prompter) Select(context.Context, string, string, []string) (int, error) {
	return 0, fmt.Errorf("unexpected selection")
}

func (p *prompter) Say(text string) { p.said.WriteString(text) }

type testMachine struct{}

var machineID = auth.MachineID{Source: "linux-machine-id", Value: "ceremony-test"}

func (testMachine) Preferred(context.Context) (auth.MachineID, error)      { return machineID, nil }
func (testMachine) Pinned(context.Context, string) (auth.MachineID, error) { return machineID, nil }

func setup(t *testing.T) (*fakeslack.Server, *auth.Manager, ceremony.Options) {
	t.Helper()
	srv := fakeslack.New(xoxc, xoxd)
	t.Cleanup(srv.Close)
	srv.ServeFixtures()
	m := auth.NewManager(auth.NewStore(auth.StoreOptions{Dir: filepath.Join(t.TempDir(), "c"), Machines: testMachine{}}))
	opts := ceremony.Options{
		Manager: m,
		NewClient: func(o slackapi.Options) *slackapi.Client {
			o.BaseURL, o.Interval = srv.URL, time.Millisecond
			return slackapi.New(o)
		},
		Random: rand.Reader,
	}
	return srv, m, opts
}

func TestLoginStoresValidatedSession(t *testing.T) {
	srv, m, opts := setup(t)
	p := &prompter{answers: []string{"xoxd-Cere%2Fmony%2BCookie%3D%3D", "yes", "abc", "365", "code 1", "code 1"}}
	opts.Prompt = p

	res, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	require.NoError(t, err)
	assert.Equal(t, "acme-fixture", res.Login.Name)
	assert.Equal(t, "T0000000001", res.Login.TeamID)
	assert.Equal(t, "U0000000001", res.Login.UserID)
	assert.Equal(t, uint64(1), res.Login.Generation)
	assert.Equal(t, int64(365), res.Login.HistoryDays, "the history prompt repeats until a number in bounds")
	assert.Contains(t, p.said.String(), "https://"+host)
	assert.Contains(t, p.said.String(), "Type a whole number from 60 to 9999")

	reg, err := m.Load(t.Context())
	require.NoError(t, err)
	l := reg.Find("acme-fixture")
	assert.Equal(t, xoxc, l.XOXC)
	assert.Equal(t, xoxd, l.XOXD, "stored decoded")
	require.NoError(t, auth.VerifyConsent(l, "code 1"))
	anchor := l.HistoryAnchorAt
	assert.False(t, anchor.IsZero())

	require.Len(t, srv.RequestsFor("ssb/redirect"), 1)
	at := srv.RequestsFor("auth.test")
	require.Len(t, at, 1)
	assert.Equal(t, xoxc, at[0].Form.Get("token"))

	p.answers = []string{xoxd, "yes"}
	res, err = ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	require.NoError(t, err)
	assert.True(t, res.Replaced)
	assert.Equal(t, uint64(2), res.Login.Generation)
	assert.Equal(t, int64(365), res.Login.HistoryDays, "a re-login asks no history question and keeps the value")
	assert.Equal(t, anchor, res.Login.HistoryFloorAt.Add(365*24*time.Hour), "the anchor survives re-login")
	assert.Empty(t, p.answers)
}

func TestLoginFailuresStoreNothing(t *testing.T) {
	tests := map[string]struct {
		answers []string
		arrange func(*fakeslack.Server)
		class   failure.Class
		message string
	}{
		"rejected cookie": {[]string{"xoxd-not-the-right-cookie-value"}, nil, failure.Auth, "rejected the d cookie"},
		"not a cookie":    {[]string{"hello"}, nil, failure.Usage, "not a d cookie"},
		"team mismatch":   {[]string{xoxd}, func(s *fakeslack.Server) { s.SetWebPage("T0OTHER") }, failure.Usage, "nothing was stored"},
		"host mismatch": {[]string{xoxd}, func(s *fakeslack.Server) {
			s.Reply("auth.test", []byte(`{"ok":true,"url":"https://other.slack.com/","team_id":"T0000000001","user_id":"U1"}`))
		}, failure.Usage, "belongs to other.slack.com"},
		"auth.test rejects token": {[]string{xoxd}, func(s *fakeslack.Server) {
			s.Inject("auth.test", fakeslack.SlackError("invalid_auth"))
		}, failure.Auth, "rejected"},
		"codes differ": {[]string{xoxd, "yes", "", "one", "two"}, nil, failure.Usage, "differ"},
		"empty code":   {[]string{xoxd, "yes", "", " ", " "}, nil, failure.Usage, "empty"},
		"slack down": {[]string{xoxd}, func(s *fakeslack.Server) {
			s.Inject("ssb/redirect", fakeslack.Status(503))
		}, failure.Remote, "cannot complete"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			srv, m, opts := setup(t)
			if tc.arrange != nil {
				tc.arrange(srv)
			}
			opts.Prompt = &prompter{answers: tc.answers}
			if name == "rejected cookie" || name == "not a cookie" || name == "auth.test rejects token" {
				opts.Preset = &ceremony.Preset{XOXD: tc.answers[0], Consent: "unused"}
			}
			_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
			f := failure.From(err)
			assert.Equal(t, tc.class, f.Class, f.Message)
			assert.Contains(t, f.Message, tc.message)
			reg, err := m.Load(t.Context())
			require.NoError(t, err)
			assert.Empty(t, reg.Logins)
		})
	}
}

func TestLoginRejectsSecondUserBeforeConsentPrompt(t *testing.T) {
	srv, m, opts := setup(t)
	opts.Prompt = &prompter{answers: []string{xoxd, "yes", "", "c", "c"}}
	_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	require.NoError(t, err)

	srv.Reply("auth.test", []byte(`{"ok":true,"url":"https://acme-fixture.slack.com/","team_id":"T0000000001","user_id":"U0000000002"}`))
	p := &prompter{answers: []string{xoxd}}
	opts.Prompt = p
	_, err = ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	f := failure.From(err)
	assert.Equal(t, failure.Usage, f.Class)
	assert.Contains(t, f.NextStep, "auth remove acme-fixture")
	assert.Len(t, p.asked, 1, "no consent prompt after the identity check fails")
	reg, _ := m.Load(t.Context())
	assert.Equal(t, "U0000000001", reg.Find("acme-fixture").UserID)
}

func TestPresetSkipsPrompts(t *testing.T) {
	_, m, opts := setup(t)
	opts.Prompt = &prompter{}
	opts.Preset = &ceremony.Preset{XOXD: xoxd, Consent: "smoke-code"}
	_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host, Name: "smoke"})
	require.NoError(t, err)
	reg, _ := m.Load(t.Context())
	require.NoError(t, auth.VerifyConsent(reg.Find("smoke"), "smoke-code"), "preset code is still hashed and verified")
	require.Error(t, auth.VerifyConsent(reg.Find("smoke"), "other"))
	assert.Equal(t, auth.DefaultHistoryDays, reg.Find("smoke").HistoryDays, "no history prompt with a preset")
}

func TestHistoryDaysFlagSkipsThePrompt(t *testing.T) {
	_, m, opts := setup(t)
	p := &prompter{answers: []string{xoxd, "yes", "c", "c"}}
	opts.Prompt, opts.HistoryDays = p, 90
	_, err := ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	require.NoError(t, err)
	reg, _ := m.Load(t.Context())
	assert.Equal(t, int64(90), reg.Find("acme-fixture").HistoryDays)
	assert.NotContains(t, p.said.String(), "history days")

	opts.HistoryDays = 400
	p.answers = []string{xoxd, "yes"}
	_, err = ceremony.Run(t.Context(), opts, ceremony.Request{Workspace: host})
	require.NoError(t, err)
	reg, _ = m.Load(t.Context())
	assert.Equal(t, int64(400), reg.Find("acme-fixture").HistoryDays, "the flag on a re-login changes the value")
}
