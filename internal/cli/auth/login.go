package auth

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/browser"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

const loginLong = `Log in to a Slack workspace as a signed-in user. A human runs this in a terminal; agents cannot.

First choose how to sign in: open a temporary browser, or paste a Slack d cookie
from a browser where you are already signed in. Use the arrow keys and Enter.
Cookie input is hidden. Choose
cookie entry for headless sessions or when sign-in requires a managed browser
or its installed extensions. Both paths use this command; no extra flag is needed.

The browser option opens an installed Chromium-family browser in a fresh profile
without automation. Sign in yourself, including Google, SSO and MFA. Once Slack
opens, quit the temporary browser. The command captures the Slack session and
removes all owned temporary files. It never uses an existing profile.
Sign-in has a five-minute limit; Ctrl-C cancels. A failed browser attempt stores
nothing and never switches methods without your choice. --browser selects an
executable. Linux and macOS are supported; WSL needs a Linux GUI browser.
No browser is downloaded. Never paste credentials into an agent conversation.

The cookie supplies the workspace token automatically. Confirm the verified
workspace and account before anything is stored. A first login asks for
history depth (--history-days skips this; default 60, range 60–9999) and a
consent code twice. Agents need that code for Slack changes. Renewal keeps the
consent code and settings; --history-days explicitly changes history depth.
Use auth reset-consent to change the code. The history anchor stays fixed.

Login returns without waiting for synchronization. Daemon health, successful
authentication, and archive readiness are separate. Check progress with
slack-cli sync status --pretty.

<workspace> is the subdomain, host, or URL: acme, acme.slack.com, or
https://acme.slack.com. The login name defaults to the stored name for that
workspace, else the subdomain.

Prompts are interactive in a human terminal; the result is plain text.
Failures are JSON on stderr.`

func newLoginCmd(deps Deps) *cobra.Command {
	var name, executable string
	var historyDays int64
	cmd := &cobra.Command{
		Use:   "login <workspace>",
		Short: "Log in to a workspace (human, in a terminal)",
		Long:  loginLong,
		Args:  cobra.ExactArgs(1),
	}
	cmd.Flags().StringVar(&name, "name", "", "login name; default: the stored name for the workspace, else its subdomain")
	cmd.Flags().Int64Var(&historyDays, "history-days", 0, "days of history before this login to fetch; default: ask, 60")
	cmd.Flags().StringVar(&executable, "browser", "", "installed Chromium-family browser executable; no existing profile is used")
	command.Human(cmd, func(cmd *cobra.Command, args []string) error {
		host, err := authreg.NormalizeWorkspace(args[0])
		if err != nil {
			return err
		}
		if name != "" && !authreg.ValidName(name) {
			return failure.New(failure.Usage,
				fmt.Sprintf("login name %q is invalid: use lowercase letters, digits, '.', '_', or '-', at most 63", name),
				"rerun with a valid --name")
		}
		if cmd.Flags().Changed("history-days") && !authreg.ValidHistoryDays(historyDays) {
			return failure.New(failure.Usage,
				fmt.Sprintf("--history-days %d is out of bounds", historyDays),
				fmt.Sprintf("pass a number of days from %d to %d", authreg.MinHistoryDays, authreg.MaxHistoryDays))
		}
		reg, err := deps.Registry()
		if err != nil {
			return err
		}
		opts := ceremony.Options{Manager: reg, NewClient: deps.SlackClient, HistoryDays: historyDays}
		if opts.Preset, err = smokePreset(deps); err != nil {
			return err
		}
		if opts.Preset == nil {
			opts.Browser = func(ctx context.Context, host string) (string, error) { return browser.Capture(ctx, host, executable) }
			if opts.Prompt, err = deps.Terminal(); err != nil {
				return err
			}
		}
		res, err := ceremony.Run(cmd.Context(), opts, ceremony.Request{Workspace: host, Name: name})
		if err != nil {
			return err
		}
		reload := command.Reload(cmd.Context(), deps.Daemon)
		writeLoginResult(cmd.OutOrStdout(), res, reload)
		writeReadiness(cmd.Context(), cmd.OutOrStdout(), deps, res.Login, reload)
		return nil
	})
	return cmd
}

// smokePreset returns the smoke harness's cookie and consent code when this
// process runs on a smoke root; elsewhere the variables are ignored.
func smokePreset(deps Deps) (*ceremony.Preset, error) {
	paths, err := deps.Paths()
	if err != nil {
		return nil, err
	}
	if !config.SmokeRoot(paths, deps.Getenv) {
		return nil, nil
	}
	p := &ceremony.Preset{XOXD: deps.Getenv(config.EnvSmokeXOXD), Consent: deps.Getenv(config.EnvSmokeConsent)}
	if p.XOXD == "" || p.Consent == "" {
		return nil, failure.New(failure.Usage,
			fmt.Sprintf("smoke login needs %s and %s", config.EnvSmokeXOXD, config.EnvSmokeConsent),
			"export both from ~/.config/slack-cli-smoke/env, then rerun")
	}
	return p, nil
}

func writeLoginResult(w io.Writer, res authreg.PutResult, daemon command.DaemonReload) {
	l := res.Login
	who := l.UserName
	if who == "" {
		who = l.UserID
	}
	team := l.TeamName
	if team == "" {
		team = l.TeamID
	}
	_, _ = fmt.Fprintf(w, "\nLogged in to %s (%s) as %s.\n", team, l.Workspace, who)
	if res.Replaced {
		_, _ = fmt.Fprintf(w, "Login %q now uses the new session (generation %d) and is active.\n", l.Name, l.Generation)
	} else {
		_, _ = fmt.Fprintf(w, "Login %q is stored and active.\n", l.Name)
	}
	if daemon.Reloaded {
		_, _ = fmt.Fprintln(w, "The daemon loaded it.")
	} else {
		_, _ = fmt.Fprintf(w, "The daemon did not load it yet: %s\nNext: %s\n", daemon.Note, daemon.NextStep)
	}
}
