package command

import (
	"bytes"
	"io"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/output"
)

// FiniteProse is Finite for a command that also supports --format prose:
// with it, render writes the same payload as text instead of the JSON
// document. Either is written only when run and render succeed.
func FiniteProse[T any](cmd *cobra.Command, kind string, run func(cmd *cobra.Command, args []string) (T, error),
	render func(w io.Writer, payload T) error,
) {
	annotate(cmd, ModeFinite)
	cmd.Annotations[output.ProseAnnotation] = "true"
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		payload, err := run(cmd, args)
		if err != nil {
			return Report(cmd, err)
		}
		if f := cmd.Flags().Lookup(output.FormatFlag); f == nil || f.Value.String() != string(output.FormatProse) {
			if err := output.WriteDocument(cmd.OutOrStdout(), kind, payload); err != nil {
				return Report(cmd, err)
			}
			return nil
		}
		var buf bytes.Buffer
		if err := render(&buf, payload); err != nil {
			return Report(cmd, err)
		}
		if _, err := buf.WriteTo(cmd.OutOrStdout()); err != nil {
			return Report(cmd, err)
		}
		return nil
	}
}
