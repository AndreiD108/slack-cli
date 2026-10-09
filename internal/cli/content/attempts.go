package content

import (
	"net/url"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func attemptsGroup(deps Deps) *cobra.Command {
	g := command.Group("attempts", "Look up recorded write attempts",
		`Every command that changes Slack is recorded as an attempt before it is sent.
Look one up when a write's outcome is unclear.`)
	g.AddCommand(attemptGetCmd(deps))
	return g
}

func attemptGetCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "get <attempt_id>",
		Short: "Show one write attempt and its outcome",
		Long: `Show the attempt with the attempt_id a write's reply or failure details named.
Reply: attempt {id, login, operation, target, state, slack, result,
created_at, updated_at}.
  state    confirmed: applied and read back from Slack; failed: not applied,
           or Slack's state contradicted it; reserved or sent: in progress;
           uncertain: Slack may or may not have applied it (the daemon
           stopped, or Slack's reply was lost); check with a read before
           writing again
  slack    Slack's reply to the write: {ok, ts?, channel?, files?, error?}
  result   the reply a confirmed attempt returned, or the error a failed or
           uncertain one returned
This reads the daemon's record only; it never asks Slack.`,
		Args: cobra.ExactArgs(1),
	}
	command.Finite(cmd, "attempt", func(cmd *cobra.Command, args []string) (any, error) {
		return command.Fetch[wire.AttemptReply](cmd, deps.Daemon, wire.PathAttemptGet, url.Values{"id": {args[0]}})
	})
	return cmd
}
