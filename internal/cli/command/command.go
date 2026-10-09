// Package command holds the helpers every slack-cli command uses to declare
// its output mode and report results, shared by the root and group packages.
package command

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/output"
)

// OutputAnnotation records a runnable command's output mode.
const OutputAnnotation = "slack-cli/output"

// Output modes.
const (
	ModeFinite  = "finite"
	ModeStream  = "stream"
	ModeService = "service"
	ModeHuman   = "human"
)

// Reported is returned once a command has written its failure to stderr; it
// carries only the exit code.
type Reported struct{ Code int }

func (r Reported) Error() string { return fmt.Sprintf("exit %d", r.Code) }

// Report writes err to stderr and returns the Reported marker for it.
func Report(cmd *cobra.Command, err error) error {
	f := failure.From(err)
	_ = failure.Write(cmd.ErrOrStderr(), f)
	return Reported{Code: f.Class.ExitCode()}
}

// UsageError builds a usage failure pointing at the command's help.
func UsageError(cmd *cobra.Command, message string) *failure.Error {
	return failure.New(failure.Usage, message, fmt.Sprintf("run `%s --help`", cmd.CommandPath()))
}

// Kinded is a payload whose document kind differs from the command's default,
// for a flag that makes the command produce another document.
type Kinded interface{ DocumentKind() string }

// Finite makes cmd a finite command: run's payload becomes one document of
// the given kind (or the payload's Kinded kind) on stdout, written only when
// run succeeds.
func Finite(cmd *cobra.Command, kind string, run func(cmd *cobra.Command, args []string) (any, error)) {
	annotate(cmd, ModeFinite)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		payload, err := run(cmd, args)
		if err != nil {
			return Report(cmd, err)
		}
		docKind := kind
		if k, ok := payload.(Kinded); ok {
			docKind = k.DocumentKind()
		}
		if err := output.WriteDocument(cmd.OutOrStdout(), docKind, payload); err != nil {
			return Report(cmd, err)
		}
		return nil
	}
}

// Stream makes cmd a stream command: run writes NDJSON records; a failure is
// reported on stderr whether or not records were already emitted.
func Stream(cmd *cobra.Command, run func(cmd *cobra.Command, args []string, w *output.StreamWriter) error) {
	annotate(cmd, ModeStream)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := run(cmd, args, output.NewStreamWriter(cmd.OutOrStdout())); err != nil {
			return Report(cmd, err)
		}
		return nil
	}
}

// Service makes cmd a long-running process that writes nothing to stdout.
func Service(cmd *cobra.Command, run func(cmd *cobra.Command, args []string) error) {
	annotate(cmd, ModeService)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := run(cmd, args); err != nil {
			return Report(cmd, err)
		}
		return nil
	}
}

// Human makes cmd a command a person runs at a terminal: run writes plain
// text for that person. Only the auth group uses it; failures stay JSON on
// stderr.
func Human(cmd *cobra.Command, run func(cmd *cobra.Command, args []string) error) {
	annotate(cmd, ModeHuman)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if err := run(cmd, args); err != nil {
			return Report(cmd, err)
		}
		return nil
	}
}

// LoginFlag is the global flag that picks the login a command acts for.
const LoginFlag = "login"

// Login returns the --login value; "" means the active login.
func Login(cmd *cobra.Command) string {
	v, _ := cmd.Flags().GetString(LoginFlag)
	return v
}

// Group returns a help-only parent command. Unknown subcommands fail as usage
// errors instead of printing help with exit 0.
func Group(use, short, long string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Long:  long,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 0 {
				return UsageError(cmd, fmt.Sprintf("unknown command %q for %q", args[0], cmd.CommandPath()))
			}
			return cmd.Help()
		},
	}
}

func annotate(cmd *cobra.Command, mode string) {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[OutputAnnotation] = mode
}
