package command

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// ConsentFlag is the flag every remote mutation requires.
const ConsentFlag = "consent-code"

// MutationAnnotation marks a command that changes Slack.
const MutationAnnotation = "slack-cli/mutation"

// RequireConsent registers --consent-code on a mutation. Commands without it
// are reads and reject the flag through FlagError.
func RequireConsent(cmd *cobra.Command) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[MutationAnnotation] = "true"
	cmd.Flags().String(ConsentFlag, "", "the login's consent code; ask the human for it, never store or guess it")
}

// IsMutation reports whether cmd was registered with RequireConsent.
func IsMutation(cmd *cobra.Command) bool {
	return cmd.Annotations[MutationAnnotation] == "true"
}

// FlagError turns flag parse errors into usage failures, with a dedicated
// message when a read is given --consent-code.
func FlagError(cmd *cobra.Command, err error) error {
	if !IsMutation(cmd) && strings.Contains(err.Error(), "--"+ConsentFlag) {
		return failure.New(failure.Usage,
			fmt.Sprintf("%s does not change Slack; only commands that do take --%s", cmd.CommandPath(), ConsentFlag),
			fmt.Sprintf("rerun without --%s", ConsentFlag))
	}
	return UsageError(cmd, err.Error())
}
