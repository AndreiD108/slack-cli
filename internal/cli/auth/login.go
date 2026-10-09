package auth

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

const loginLong = `Log in to a Slack workspace with the browser session of a signed-in user.
A human runs this in a terminal; agents cannot.

The command asks for the value of the browser's "d" cookie (input hidden),
derives the workspace token from it, checks the identity with Slack, asks on a
first login how many days of history to fetch (--history-days skips the
question; default 60, between 60 and 9999, counted from this login and
changed later with ` + "`slack-cli sync enable --history-days`" + `), then asks twice
for a consent code: agents must present that code for every command that
changes Slack. Logging in again to a stored workspace replaces its session
and keeps its settings.

<workspace> is the subdomain, host, or URL: acme, acme.slack.com, or
https://acme.slack.com. The login name defaults to the stored name for that
workspace, else the subdomain.

Output is plain text for the human; failures are JSON on stderr.`

func newLoginCmd(deps Deps) *cobra.Command {
	var name string
	var historyDays int64
	cmd := &cobra.Command{
		Use:   "login <workspace>",
		Short: "Log in to a workspace (human, in a terminal)",
		Long:  loginLong,
		Args:  cobra.ExactArgs(1),
	}
	cmd.Flags().StringVar(&name, "name", "", "login name; default: the stored name for the workspace, else its subdomain")
	cmd.Flags().Int64Var(&historyDays, "history-days", 0, "days of history before this login to fetch; default: ask, 60")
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
			if opts.Prompt, err = deps.Terminal(); err != nil {
				return err
			}
		}
		res, err := ceremony.Run(cmd.Context(), opts, ceremony.Request{Workspace: host, Name: name})
		if err != nil {
			return err
		}
		writeLoginResult(cmd.OutOrStdout(), res, command.Reload(cmd.Context(), deps.Daemon))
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
