package auth

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
)

func newResetConsentCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use: "reset-consent", Short: "Choose a new consent code (human, in a terminal)",
		Long: "A human chooses a new consent code for --login or the active login. Input is hidden and must match twice. No Slack credentials or sync settings change. No old code is needed: anyone using this account on this machine can reset it. Agents cannot run this command. A successful daemon reload applies the code to subsequent checks; requests already authorized may finish. If reload fails, a running daemon may still accept the old code until restarted.",
		Args: cobra.NoArgs,
	}
	command.Human(cmd, func(cmd *cobra.Command, _ []string) error {
		p, err := deps.Terminal(cmd.CommandPath())
		if err != nil {
			return err
		}
		m, err := deps.Registry()
		if err != nil {
			return err
		}
		res, err := ceremony.ResetConsent(cmd.Context(), ceremony.Options{Manager: m, Prompt: p}, command.Login(cmd))
		if err != nil {
			return err
		}
		reload := command.Reload(cmd.Context(), deps.Daemon)
		_, _ = fmt.Fprintf(cmd.OutOrStdout(), "Consent code saved for login %q. Slack credentials and sync settings are unchanged.\n", res.Name)
		if reload.Reloaded {
			_, _ = fmt.Fprintln(cmd.OutOrStdout(), "The daemon loaded the new code for subsequent checks. Already authorized requests may finish.")
		} else {
			_, _ = fmt.Fprintf(cmd.OutOrStdout(), "A running daemon may still accept the old code. %s\nNext: %s\n", reload.Note, reload.NextStep)
		}
		return nil
	})
	return cmd
}
