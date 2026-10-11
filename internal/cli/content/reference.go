package content

import (
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/slackref"
	"github.com/spf13/cobra"
)

const urlHelp = `
URL alternative: pass one quoted HTTPS Slack URL instead of the positional
IDs. Supports workspace /archives links and app.slack.com/client links.
The URL must belong to the active or explicit --login workspace; a mismatch
fails without switching logins. URLs are decoded only; reads stay local.`

func readReference(cmd *cobra.Command, args []string, history, thread bool) (slackref.Reference, error) {
	if !slackref.IsURL(args[0]) {
		if !history && len(args) != 2 {
			return slackref.Reference{}, command.UsageError(cmd, "pass a conversation ID and timestamp, or one Slack URL")
		}
		r := slackref.Reference{Conversation: args[0]}
		if !history {
			r.TS, r.ThreadTS = args[1], args[1]
		}
		return r, nil
	}
	if len(args) != 1 {
		return slackref.Reference{}, command.UsageError(cmd, "a Slack URL replaces both positional IDs; do not add a timestamp")
	}
	r, err := slackref.Parse(args[0])
	if err != nil {
		return r, err
	}
	if history {
		return r, nil
	}
	if thread {
		if r.ThreadTS == "" {
			r.ThreadTS = r.TS
		}
		if r.ThreadTS != "" {
			return r, nil
		}
	} else if r.TS != "" {
		return r, nil
	}
	return r, command.UsageError(cmd, "the Slack URL lacks the message or thread reference this command needs")
}
