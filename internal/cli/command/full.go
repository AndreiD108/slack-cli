package command

import "github.com/spf13/cobra"

// FullFlag asks a read for the full stored record instead of the compact one.
const FullFlag = "full"

// FullAnnotation marks a read command that accepts --full.
const FullAnnotation = "slack-cli/full"

// FullHelp ends the help of every read that accepts --full.
const FullHelp = `
--full returns the full stored record instead of the compact one: reactions
carry their members, files their title and permalink. Attachments are the
same summary either way; Slack's raw message is never returned.`

// AcceptFull registers --full on a read whose records have a compact and a
// full form. Other commands reject the flag as usage.
func AcceptFull(cmd *cobra.Command) *bool {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[FullAnnotation] = "true"
	return cmd.Flags().Bool(FullFlag, false, "return the full stored record instead of the compact one")
}

// AcceptsFull reports whether cmd was registered with AcceptFull.
func AcceptsFull(cmd *cobra.Command) bool {
	return cmd.Annotations[FullAnnotation] == "true"
}
