// Package files is the files command group: downloading a file a stored
// message shares, through the daemon.
package files

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// downloadTimeout bounds one download; the daemon removes the partial file
// when the CLI gives up.
const downloadTimeout = 30 * time.Minute

// Deps are the services the group uses; called only inside command bodies.
type Deps struct {
	Daemon func() (*client.Client, error)
}

// NewGroup builds the files group.
func NewGroup(deps Deps) *cobra.Command {
	g := command.Group("files", "Download files shared in messages",
		`Fetch the body of a file that a stored message shares. Upload files with
`+"`slack-cli messages send --file`"+` or `+"`messages reply --file`"+`.`)
	g.AddCommand(downloadCmd(deps))
	return g
}

func downloadCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "download <file_id> --out <path>",
		Short: "Download a file to a path",
		Long: `Download the file with id file_id (the files[].id field of messages get,
messages history, threads replies, or search) to --out. --out names the file to
create, or an existing directory, which gets the file's Slack name. An
existing file is never replaced: the command fails with class conflict.
The body goes to disk only, never to stdout; a failed or interrupted
download leaves no file. This reads Slack content and needs no consent code.
The file must be in a message of the local archive; the daemon fetches it
from Slack with the login's session.

Reply: id, name, title, mimetype, size (Slack's), path (absolute, as
written), bytes (written), messages [{conversation, ts}] (stored messages
sharing the file, newest first; with conversation, input to messages get).
Slack answering with its sign-in page is class auth when the session has
expired, else not_found (deleted, or private to others).`,
		Args: cobra.ExactArgs(1),
	}
	var out string
	cmd.Flags().StringVar(&out, "out", "", "file to create, or an existing directory (required)")
	command.Finite(cmd, "file_downloaded", func(cmd *cobra.Command, args []string) (any, error) {
		if out == "" {
			return nil, command.UsageError(cmd, "--out is required: the body is written to disk, never to stdout")
		}
		abs, err := filepath.Abs(out)
		if err != nil {
			return nil, failure.New(failure.Usage, fmt.Sprintf("cannot resolve --out %s: %v", out, err), "pass an absolute --out path")
		}
		c, err := deps.Daemon()
		if err != nil {
			return nil, err
		}
		var reply wire.FileDownloaded
		v := url.Values{"id": {args[0]}, "out": {abs}}
		err = c.Do(cmd.Context(), client.Call{
			Method: http.MethodGet, Path: wire.PathFileDownload + "?" + v.Encode(),
			Login: command.Login(cmd), Timeout: downloadTimeout,
		}, &reply)
		if err != nil {
			return nil, err
		}
		return reply, nil
	})
	return cmd
}
