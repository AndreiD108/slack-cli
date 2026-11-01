// Package cli builds the slack-cli command tree and maps every outcome to the
// agent output contract and a stable exit code.
package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/auth/ceremony"
	"github.com/AndreiD108/slack-cli/internal/cli/auth"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/cli/content"
	"github.com/AndreiD108/slack-cli/internal/cli/drafts"
	"github.com/AndreiD108/slack-cli/internal/cli/files"
	"github.com/AndreiD108/slack-cli/internal/cli/inbox"
	"github.com/AndreiD108/slack-cli/internal/cli/personal"
	"github.com/AndreiD108/slack-cli/internal/cli/search"
	synccli "github.com/AndreiD108/slack-cli/internal/cli/sync"
	"github.com/AndreiD108/slack-cli/internal/cli/watch"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/output"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// Dependencies are process services commands use. Every field is a function
// called only when a command body runs, so building the tree and rendering
// help have no side effects; the help audit enforces both.
type Dependencies struct {
	// RunDaemon serves the daemon until the context ends.
	RunDaemon func(context.Context) error
	// Paths resolves socket, data, and configuration locations.
	Paths func() (config.Paths, error)
	// Getenv reads the process environment.
	Getenv func(string) string
	// Registry opens the login registry.
	Registry func() (*authreg.Manager, error)
	// Daemon returns a client for the daemon socket.
	Daemon func() (*client.Client, error)
	// Terminal returns the human's terminal, or a usage failure when there is none.
	Terminal func(path string) (ceremony.Prompter, error)
	// SlackClient builds a Slack client for the login ceremony.
	SlackClient func(slackapi.Options) *slackapi.Client
}

// Options configure one invocation.
type Options struct {
	Args    []string
	Stdout  io.Writer
	Stderr  io.Writer
	Version string
	Deps    Dependencies
}

const rootLong = `slack-cli is a Slack client for agents. A local daemon owns the Slack
connection and a local archive; commands are its clients. Reads answer from
the archive, never from Slack, and never wait for sync; a reply carries
freshness only while what it reads is still being fetched or sync is off.

Common flow:
  slack-cli search <words>                     find messages, or
  slack-cli conversations resolve <name>       name -> conversation id
  slack-cli messages history <id>              latest messages, newest first
  slack-cli threads replies <id> <thread_ts>   one thread
  slack-cli messages reply <id> <thread_ts> --text ... --consent-code <code>
Each leaf --help lists its reply fields and which commands they feed.

Output contract:
  finite commands  one JSON document on stdout:
                   {"schema":"slack-cli/v1","kind":...}
  stream commands  NDJSON on stdout, one {"kind":...} object per line, flushed
  failures         stdout empty (or a stream's records so far), and one line
                   on stderr: {"error":{"class","message","next_step","details"?}}
                   act on next_step; class maps to the exit code:
                   internal=1 usage=2 auth=3 consent=4 not_found=5 conflict=6
                   remote=7 daemon=8 canceled=130

Commands act for the active login; --login <name> picks another
(` + "`slack-cli auth list`" + ` shows the names). Commands that change Slack, and
` + "`auth remove`" + `, require that login's --consent-code; ask the human for it.
Ordinary drafts create/edit/delete are exempt: they never publish or share
files. Scheduled changes and publication are not part of that exception.
Help never authenticates, starts the daemon, creates files, or uses the network.`

// NewRoot builds the command tree.
func NewRoot(opts Options) *cobra.Command {
	var format output.Format
	root := command.Group("slack-cli", "Slack client for agents", rootLong)
	root.SilenceErrors = true
	root.SilenceUsage = true
	root.CompletionOptions.DisableDefaultCmd = true
	root.SetOut(opts.Stdout)
	root.SetErr(opts.Stderr)
	root.SetFlagErrorFunc(command.FlagError)
	output.RegisterFormatFlag(root.PersistentFlags(), &format)
	root.PersistentFlags().String(command.LoginFlag, "", "login to act for; default: the active login")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if format == output.FormatProse && cmd.Annotations[output.ProseAnnotation] == "" {
			return failure.New(failure.Usage,
				fmt.Sprintf("%s supports only --format json", cmd.CommandPath()),
				"rerun without --format")
		}
		return nil
	}
	installHelp(root)

	root.AddCommand(
		newVersionCmd(opts.Version),
		newUpdateCmd(opts.Version),
		newDaemonCmd(opts.Deps),
		newPathsCmd(opts.Deps),
		newHealthCmd(opts.Deps),
		newVacuumCmd(opts.Deps),
		auth.NewGroup(auth.Deps{
			Paths:       opts.Deps.Paths,
			Getenv:      opts.Deps.Getenv,
			Registry:    opts.Deps.Registry,
			Daemon:      opts.Deps.Daemon,
			Terminal:    opts.Deps.Terminal,
			SlackClient: opts.Deps.SlackClient,
		}),
		synccli.NewGroup(synccli.Deps{Registry: opts.Deps.Registry, Daemon: opts.Deps.Daemon}),
	)
	root.AddCommand(content.NewGroups(content.Deps{Daemon: opts.Deps.Daemon})...)
	root.AddCommand(files.NewGroup(files.Deps{Daemon: opts.Deps.Daemon}))
	root.AddCommand(inbox.NewGroup(inbox.Deps{Daemon: opts.Deps.Daemon}))
	root.AddCommand(drafts.NewGroup(drafts.Deps{Daemon: opts.Deps.Daemon}))
	root.AddCommand(personal.NewGroups(personal.Deps{Daemon: opts.Deps.Daemon})...)
	root.AddCommand(watch.NewCommand(watch.Deps{Daemon: opts.Deps.Daemon}))
	root.AddCommand(search.NewCommand(search.Deps{Daemon: opts.Deps.Daemon}))
	return root
}

// Execute runs one invocation and returns its exit code.
func Execute(ctx context.Context, opts Options) int {
	return executeRoot(ctx, NewRoot(opts), opts)
}

func executeRoot(ctx context.Context, root *cobra.Command, opts Options) (code int) {
	defer func() {
		if r := recover(); r != nil {
			code = write(opts.Stderr, failure.New(failure.Internal, "internal panic",
				"rerun once; if it repeats, report it with the command line and this error").
				WithDetails(map[string]any{"panic": fmt.Sprint(r)}))
		}
	}()

	root.SetArgs(opts.Args)
	cmd, err := root.ExecuteContextC(ctx)
	if err == nil {
		return 0
	}
	if reported, ok := errors.AsType[command.Reported](err); ok {
		return reported.Code
	}
	if f, ok := errors.AsType[*failure.Error](err); ok {
		return write(opts.Stderr, f)
	}
	return write(opts.Stderr, command.UsageError(cmd, err.Error()))
}

func write(stderr io.Writer, f *failure.Error) int {
	_ = failure.Write(stderr, f)
	return f.Class.ExitCode()
}
