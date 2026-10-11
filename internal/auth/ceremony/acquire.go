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
	guided := opts.Preset == nil && opts.Browser != nil
	if opts.Preset != nil {
		raw = opts.Preset.XOXD
	}
	if guided {
		opts.Prompt.Say("Opening a temporary browser for " + host + ". Sign in yourself, including SSO or MFA. The window closes after cookie capture. The wait is limited to five minutes; close it to use manual entry.\n")
		var err error
		raw, err = opts.Browser(ctx, host)
		if ctx.Err() != nil {
			return "", nil, nil, ctx.Err()
		}
		if err != nil {
			opts.Prompt.Say("Guided login unavailable: " + err.Error() + ". Use hidden manual cookie entry instead.\n")
			raw = ""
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
		if opts.Preset != nil {
			return "", nil, nil, err
		}
		opts.Prompt.Say("That cookie could not authenticate the selected workspace. Nothing was stored. Copy the d cookie again, or press Ctrl-C to cancel.\n")
		if guided {
			opts.Prompt.Say(instructions(host))
			guided = false
		}
		raw = ""
	}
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
