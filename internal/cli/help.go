package cli

import (
	"bytes"
	"regexp"

	"github.com/spf13/cobra"
)

var ansiEscape = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\r`)

// installHelp renders cobra's help into a buffer and writes it without
// terminal escapes, so help stays plain text whatever templates produce.
func installHelp(root *cobra.Command) {
	render := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		out := cmd.OutOrStdout()
		var buf bytes.Buffer
		cmd.SetOut(&buf)
		render(cmd, args)
		cmd.SetOut(out)
		_, _ = out.Write(ansiEscape.ReplaceAll(buf.Bytes(), nil))
	})
}
