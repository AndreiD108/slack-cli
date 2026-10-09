// Package ceremony runs `auth login`: it turns a pasted d cookie into a
// validated, stored login.
package ceremony

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strconv"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// Prompter talks to the human at the terminal.
type Prompter interface {
	// Secret reads one line without echo; it returns when ctx ends.
	Secret(ctx context.Context, prompt string) (string, error)
	// Line reads one echoed line; it returns when ctx ends.
	Line(ctx context.Context, prompt string) (string, error)
	// Say writes instructions for the human.
	Say(text string)
}

// Preset replaces the prompts when the smoke harness supplies the values.
type Preset struct {
	XOXD    string
	Consent string
}

// Options configure one login.
type Options struct {
	Manager *auth.Manager
	Prompt  Prompter
	Preset  *Preset // nil: prompt
	// HistoryDays skips the history prompt; 0 prompts on a first login and
	// keeps the stored value on a re-login. The caller checks the bounds.
	HistoryDays int64
	// NewClient builds the Slack client for the ceremony; tests point it at a
	// fake server. Default slackapi.New.
	NewClient func(slackapi.Options) *slackapi.Client
	Random    io.Reader
}

// Request names the workspace host and, optionally, the login name.
type Request struct {
	Workspace string // normalized host
	Name      string // "" picks the stored name for the team, else the subdomain
}

// Run performs the ceremony: cookie, token, identity check, consent code,
// atomic commit. Nothing is written unless every step succeeds.
func Run(ctx context.Context, opts Options, req Request) (auth.PutResult, error) {
	if opts.NewClient == nil {
		opts.NewClient = slackapi.New
	}
	if opts.Random == nil {
		opts.Random = rand.Reader
	}
	host := req.Workspace

	raw := ""
	if opts.Preset != nil {
		raw = opts.Preset.XOXD
	} else {
		opts.Prompt.Say(instructions(host))
		var err error
		if raw, err = opts.Prompt.Secret(ctx, "d cookie value (input hidden): "); err != nil {
			return auth.PutResult{}, err
		}
	}
	xoxd, err := NormalizeCookie(raw)
	if err != nil {
		return auth.PutResult{}, err
	}

	creds := &sessionCreds{s: slackapi.Session{Workspace: host, XOXD: xoxd, Generation: 0}}
	client := opts.NewClient(slackapi.Options{Credentials: creds})
	tok, err := client.WebToken(ctx)
	if err != nil {
		return auth.PutResult{}, slackFailure(host, err)
	}
	creds.s.XOXC = tok.XOXC
	who, err := client.AuthTest(ctx)
	if err != nil {
		return auth.PutResult{}, slackFailure(host, err)
	}
	if err := checkIdentity(host, tok, who); err != nil {
		return auth.PutResult{}, err
	}

	reg, err := opts.Manager.Load(ctx)
	if err != nil {
		return auth.PutResult{}, err
	}
	in := auth.NewLogin{
		Name: req.Name, Workspace: host, TeamID: who.TeamID, TeamName: who.Team,
		UserID: who.UserID, UserName: who.User, XOXC: tok.XOXC, XOXD: xoxd,
	}
	if in.Name == "" {
		in.Name = auth.DefaultName(host)
		if held := reg.FindTeam(who.TeamID); held != nil {
			in.Name = held.Name
		}
	}
	if !auth.ValidName(in.Name) {
		return auth.PutResult{}, failure.New(failure.Usage,
			fmt.Sprintf("login name %q is invalid: use lowercase letters, digits, '.', '_', or '-', at most 63", in.Name),
			"rerun with a valid --name")
	}
	if err := auth.CheckPut(reg, in); err != nil {
		return auth.PutResult{}, err
	}
	if in.HistoryDays, err = historyDays(ctx, opts, reg.FindTeam(who.TeamID) == nil); err != nil {
		return auth.PutResult{}, err
	}

	code, err := consentCode(ctx, opts, in.Name)
	if err != nil {
		return auth.PutResult{}, err
	}
	if in.Consent, err = auth.NewConsentVerifier(opts.Random, code); err != nil {
		return auth.PutResult{}, failure.New(failure.Usage, "the consent code is empty", "rerun and type a non-empty consent code")
	}
	return opts.Manager.Put(ctx, in)
}

func instructions(host string) string {
	return fmt.Sprintf(`Log in to %[1]s

1. Open https://%[1]s in a browser and sign in.
2. Open the browser's developer tools:
   Chrome or Edge: Application > Storage > Cookies > https://app.slack.com
   Firefox: Storage > Cookies > https://app.slack.com
3. Copy the value of the cookie named "d" (it starts with xoxd-).

The value is a password for your Slack account; paste it only here.
`, host)
}

// NormalizeCookie accepts the d value as DevTools shows it, URL-encoded or
// not, with or without a leading "d=", and returns it URL-decoded.
func NormalizeCookie(raw string) (string, error) {
	v := strings.TrimSpace(raw)
	v = strings.TrimPrefix(v, "d=")
	if strings.Contains(v, "%") {
		decoded, err := url.QueryUnescape(v)
		if err != nil {
			return "", badCookie()
		}
		v = decoded
	}
	if !strings.HasPrefix(v, "xoxd-") || len(v) < 20 || strings.ContainsAny(v, " \t\r\n;") {
		return "", badCookie()
	}
	return v, nil
}

func badCookie() *failure.Error {
	return failure.New(failure.Usage, "that is not a d cookie value; it starts with xoxd- and has no spaces",
		"rerun and paste the whole value of the cookie named d")
}

func checkIdentity(host string, tok *slackapi.WebToken, who *slackapi.AuthTest) error {
	whoHost := ""
	if u, err := url.Parse(who.URL); err == nil {
		whoHost = strings.ToLower(u.Hostname())
	}
	if whoHost != host || (tok.TeamID != "" && tok.TeamID != who.TeamID) || who.TeamID == "" || who.UserID == "" {
		return failure.New(failure.Usage,
			fmt.Sprintf("the session belongs to %s (team %s), not %s; nothing was stored", whoHost, who.TeamID, host),
			fmt.Sprintf("rerun `slack-cli auth login %s` if that workspace is the one wanted", whoHost)).
			WithDetails(map[string]any{"workspace": host, "session_workspace": whoHost, "session_team": who.TeamID, "page_team": tok.TeamID})
	}
	return nil
}

// historyDays is the login's history days: the flag when given; else, on a
// first login, the prompted value or the default; else 0, which keeps the
// stored value.
func historyDays(ctx context.Context, opts Options, first bool) (int64, error) {
	if opts.HistoryDays != 0 || !first || opts.Preset != nil {
		return opts.HistoryDays, nil
	}
	opts.Prompt.Say(fmt.Sprintf(`
How many days of history before today should the archive hold? The daemon
fetches that much once, then keeps everything new. A larger value costs disk
and crawl time now (a busy workspace runs to gigabytes and days per year);
raising it later with `+"`slack-cli sync enable --history-days N`"+` is one command
and fetches only the difference. Lowering it later deletes nothing.
Default %d, at most %d.
`, auth.DefaultHistoryDays, auth.MaxHistoryDays))
	for {
		line, err := opts.Prompt.Line(ctx, fmt.Sprintf("history days [%d]: ", auth.DefaultHistoryDays))
		if err != nil {
			return 0, err
		}
		if strings.TrimSpace(line) == "" {
			return auth.DefaultHistoryDays, nil
		}
		days, err := strconv.ParseInt(strings.TrimSpace(line), 10, 64)
		if err == nil && auth.ValidHistoryDays(days) {
			return days, nil
		}
		opts.Prompt.Say(fmt.Sprintf("Type a whole number from %d to %d, or press Enter for %d.",
			auth.MinHistoryDays, auth.MaxHistoryDays, auth.DefaultHistoryDays))
	}
}

func consentCode(ctx context.Context, opts Options, name string) (string, error) {
	if opts.Preset != nil {
		return opts.Preset.Consent, nil
	}
	opts.Prompt.Say(fmt.Sprintf(`
Choose a consent code for login %q. Agents must present it for every
command that changes Slack, so only give it to an agent for a change you
approve. It is not a password; only a hash of it is stored.
`, name))
	first, err := opts.Prompt.Secret(ctx, "consent code (input hidden): ")
	if err != nil {
		return "", err
	}
	second, err := opts.Prompt.Secret(ctx, "repeat the consent code: ")
	if err != nil {
		return "", err
	}
	if first != second {
		return "", failure.New(failure.Usage, "the two consent codes differ; nothing was stored", "rerun and type the same code twice")
	}
	return first, nil
}

// slackFailure maps a ceremony call's error for the human at the prompt.
func slackFailure(host string, err error) error {
	if errors.Is(err, slackapi.ErrSessionInvalid) {
		return failure.Wrap(failure.Auth, fmt.Sprintf("Slack rejected the d cookie for %s; nothing was stored", host),
			fmt.Sprintf("copy the d cookie again from a browser signed in to %s, then rerun `slack-cli auth login %s`", host, host), err)
	}
	if errors.Is(err, context.Canceled) {
		return failure.From(err)
	}
	if rl, ok := errors.AsType[*slackapi.RateLimitedError](err); ok {
		return failure.Wrap(failure.Remote, "Slack is rate limiting this login", fmt.Sprintf("wait %s, then rerun", rl.RetryAfter), err)
	}
	return failure.Wrap(failure.Remote, "cannot complete the login with Slack: "+err.Error(),
		"check the network connection and the workspace name, then rerun", err)
}

type sessionCreds struct{ s slackapi.Session }

func (c *sessionCreds) Session(context.Context) (slackapi.Session, error) { return c.s, nil }
