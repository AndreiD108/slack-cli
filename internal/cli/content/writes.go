package content

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// writesHelp ends every content mutation leaf's help.
const writesHelp = command.WritesHelp + `
A reply with local_pending true: Slack applied the write but the local
archive did not take it yet. For a message write or conversations open,
rerun the same command with --attempt-id <attempt_id> to retry the local
update; Slack is not contacted again. A join, leave, or reaction reaches the
archive through sync (` + "`slack-cli sync status`" + `).`

// contentFlags registers --text and --blocks.
func contentFlags(cmd *cobra.Command, text, blocks *string) {
	cmd.Flags().StringVar(text, "text", "", "message text in Slack mrkdwn; <@U123> mentions a member, <#C123> a channel")
	cmd.Flags().StringVar(blocks, "blocks", "", "file holding a JSON array of Slack blocks, or - for stdin")
}

// readBlocks loads --blocks: a file or stdin, holding a JSON array.
func readBlocks(cmd *cobra.Command, src string) (json.RawMessage, error) {
	if src == "" {
		return nil, nil
	}
	var raw []byte
	var err error
	if src == "-" {
		raw, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), maxBlocks+1))
	} else {
		raw, err = readFileLimited(src)
	}
	if err != nil {
		return nil, failure.New(failure.Usage, fmt.Sprintf("cannot read --blocks %s: %v", src, err), "pass a readable file, or - for stdin")
	}
	if len(raw) > maxBlocks {
		return nil, failure.New(failure.Usage, "--blocks is larger than 512 KiB", "Slack allows at most 50 blocks; send fewer")
	}
	var blocks []json.RawMessage
	if err := json.Unmarshal(raw, &blocks); err != nil || len(blocks) == 0 {
		return nil, failure.New(failure.Usage, "--blocks is not a non-empty JSON array",
			`pass a JSON array of block objects, e.g. [{"type":"section","text":{"type":"mrkdwn","text":"hi"}}]`)
	}
	return json.RawMessage(raw), nil
}

const maxBlocks = 512 << 10

func readFileLimited(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	return io.ReadAll(io.LimitReader(f, maxBlocks+1))
}

// uploads holds --file and --file-title.
type uploads struct {
	paths  []string
	titles []string
}

func uploadFlags(cmd *cobra.Command) *uploads {
	u := &uploads{}
	cmd.Flags().StringArrayVar(&u.paths, "file", nil, "file to upload and share in the message; repeatable")
	cmd.Flags().StringArrayVar(&u.titles, "file-title", nil, "title of the --file at the same position; repeatable")
	return u
}

// resolve returns the files as absolute paths, since the daemon's working
// directory is not the caller's, and their total size.
func (u *uploads) resolve(blocks, broadcast bool) ([]string, int64, error) {
	if len(u.paths) == 0 {
		if len(u.titles) > 0 {
			return nil, 0, failure.New(failure.Usage, "--file-title without --file", "pass a --file for each --file-title")
		}
		return nil, 0, nil
	}
	switch {
	case blocks:
		return nil, 0, failure.New(failure.Usage, "--file cannot go with --blocks: Slack shares uploaded files with text only",
			"send the files with --text, then the blocks as another message")
	case broadcast:
		return nil, 0, failure.New(failure.Usage, "--file cannot go with --broadcast: Slack shares uploaded files in the thread only",
			"reply with the files, then post a link to the reply with `slack-cli messages send`")
	case len(u.titles) > len(u.paths):
		return nil, 0, failure.New(failure.Usage, fmt.Sprintf("%d --file-title values for %d --file values", len(u.titles), len(u.paths)),
			"pass at most one --file-title per --file; the n-th title goes to the n-th file")
	}
	abs := make([]string, len(u.paths))
	var total int64
	for i, p := range u.paths {
		a, err := filepath.Abs(p)
		if err != nil {
			return nil, 0, failure.New(failure.Usage, fmt.Sprintf("cannot resolve --file %s: %v", p, err), "pass an absolute path")
		}
		abs[i] = a
		// Size only sets the wait; the daemon checks the file, and skips that
		// check when the attempt id replays a recorded write.
		if st, err := os.Stat(a); err == nil {
			total += st.Size()
		}
	}
	return abs, total, nil
}

// uploadWait is the extra time to wait for a write that uploads n bytes.
func uploadWait(n int64) time.Duration {
	if n == 0 {
		return 0
	}
	return wire.UploadAllowance(n)
}
