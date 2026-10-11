package ceremony

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

func authenticate(ctx context.Context, opts Options, host string) (string, *slackapi.WebToken, *slackapi.AuthTest, error) {
	raw := ""
	guided := false
	if opts.Preset == nil && opts.Browser != nil {
		var err error
		guided, err = chooseBrowser(ctx, opts.Prompt)
		if err != nil {
			return "", nil, nil, err
		}
	}
	if opts.Preset != nil {
		raw = opts.Preset.XOXD
	}
	if guided {
		opts.Prompt.Say("Opening a temporary browser for " + host + ". Sign in yourself, including Google, SSO or MFA. Once Slack opens, quit this temporary browser to finish login. Sign-in has a five-minute limit; Ctrl-C cancels.\n")
		var err error
		raw, err = opts.Browser(ctx, host)
		if ctx.Err() != nil {
			return "", nil, nil, ctx.Err()
		}
		if err != nil {
			return "", nil, nil, failure.New(failure.Auth, "guided browser login failed: "+err.Error(), "resolve the reported browser problem, then rerun slack-cli auth login "+host)
		}
		if raw == "" {
			return "", nil, nil, failure.New(failure.Auth, "guided browser login did not complete; nothing was stored", "run slack-cli auth login "+host+" again, sign in, then quit the temporary browser after Slack opens")
		}
	}
	if raw == "" && opts.Preset == nil {
		opts.Prompt.Say(instructions(host))
	}
	for {
		if raw == "" && opts.Preset == nil {
			var err error
			raw, err = opts.Prompt.Secret(ctx, "d cookie value (input hidden): ")
			if err != nil {
				return "", nil, nil, err
			}
		}
		xoxd, err := NormalizeCookie(raw)
		if err == nil {
			creds := &sessionCreds{s: slackapi.Session{Workspace: host, XOXD: xoxd}}
			client := opts.NewClient(slackapi.Options{Credentials: creds})
			var tok *slackapi.WebToken
			tok, err = client.WebToken(ctx)
			if err == nil {
				creds.s.XOXC = tok.XOXC
				var who *slackapi.AuthTest
				who, err = client.AuthTest(ctx)
				if err == nil {
					if e := checkIdentity(host, tok, who); e != nil {
						return "", nil, nil, e
					}
					return xoxd, tok, who, nil
				}
			}
			if !errors.Is(err, slackapi.ErrSessionInvalid) {
				return "", nil, nil, slackFailure(host, err)
			}
			err = slackFailure(host, err)
		}
		if opts.Preset != nil || guided {
			return "", nil, nil, err
		}
		opts.Prompt.Say("That cookie could not authenticate the selected workspace. Nothing was stored. Copy the d cookie again, or press Ctrl-C to cancel.\n")
		raw = ""
	}
}

func chooseBrowser(ctx context.Context, p Prompter) (bool, error) {
	choice, err := p.Select(ctx, "How would you like to sign in?",
		"Use an existing browser if your organization requires browser extensions.",
		[]string{"Open a temporary browser (Google, SSO or MFA)", "Paste a cookie from your existing browser (input hidden)"})
	return choice == 0, err
}

func confirmIdentity(ctx context.Context, p Prompter, in auth.NewLogin) error {
	p.Say(fmt.Sprintf("Verified workspace %s (%s, %s), account %s (%s). This will store login %q and make it active.\n", in.TeamName, in.Workspace, in.TeamID, in.UserName, in.UserID, in.Name))
	answer, err := p.Line(ctx, "Use this workspace and account? [y/N]: ")
	if err != nil {
		return err
	}
	if strings.EqualFold(strings.TrimSpace(answer), "y") || strings.EqualFold(strings.TrimSpace(answer), "yes") {
		return nil
	}
	return failure.New(failure.Canceled, "login canceled; nothing was stored", "run slack-cli auth login with the workspace and account you want")
}
