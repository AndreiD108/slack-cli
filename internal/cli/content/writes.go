package content

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// writeTimeout outlasts the daemon's own bound on a mutation, so the CLI
// gets the recorded outcome rather than timing out first.
const writeTimeout = 2 * time.Minute

// writesHelp ends every mutation leaf's help.
const writesHelp = `

This changes Slack. It needs --consent-code: ask the human for the code; it
authorizes this one request only. The daemon records the write as an
attempt, sends it to Slack once, reads Slack back to confirm it, and updates
the local archive, so reads show the change at once. Arguments that name a
conversation take an id, name, #name, or @member (that member's DM), matched
exactly; several matches fail with the candidate ids.
--attempt-id: by default every run is a new attempt. Pass the attempt_id of
an earlier reply or failure to get that attempt's recorded outcome without
sending again.
Failures carry details.attempt_id and details.attempt_state:
  failed     Slack did not apply the write; the class and next_step say why
  uncertain  Slack may have applied it: do not rerun before the check that
             next_step names; ` + "`slack-cli attempts get <attempt_id>`" + ` shows the record
Class conflict: Slack accepted the write but reading it back contradicts it;
details.observed holds what Slack returned.
A reply with local_pending true: Slack applied the write but the local
archive did not take it yet. For a message write or conversations open,
rerun the same command with --attempt-id <attempt_id> to retry the local
update; Slack is not contacted again. A join, leave, or reaction reaches the
archive through sync (` + "`slack-cli sync status`" + `).`

// writeFlags registers the consent code and --attempt-id on a mutation.
func writeFlags(cmd *cobra.Command) *string {
	command.RequireConsent(cmd)
	id := cmd.Flags().String("attempt-id", "", "reuse an earlier attempt's id to get its recorded outcome; default a new id")
	return id
}

// newAttemptID returns a fresh random attempt id.
func newAttemptID() string {
	b := make([]byte, 15)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

// attemptOr returns the --attempt-id value, or a new id.
func attemptOr(flag *string) string {
	if *flag != "" {
		return *flag
	}
	return newAttemptID()
}

// write POSTs a mutation for the command's login with its consent code and
// returns the decoded reply. A failure after the request may have reached
// the daemon names the attempt, since Slack may have applied it.
func write[T any](cmd *cobra.Command, deps Deps, path, attemptID string, body any) (any, error) {
	return writeWithin[T](cmd, deps, path, attemptID, body, writeTimeout)
}

// writeWithin is write with its own wait for the daemon's reply.
func writeWithin[T any](cmd *cobra.Command, deps Deps, path, attemptID string, body any, timeout time.Duration) (any, error) {
	c, err := deps.Daemon()
	if err != nil {
		return nil, err
	}
	var reply T
	err = c.Do(cmd.Context(), client.Call{
		Method: http.MethodPost, Path: path, Body: body, Timeout: timeout,
		ConsentCode: command.ConsentCode(cmd), Login: command.Login(cmd),
	}, &reply)
	if err == nil {
		return reply, nil
	}
	check := fmt.Sprintf("once the daemon answers, run `slack-cli attempts get %s`: confirmed or failed is final; "+
		"reserved, sent, or uncertain means check Slack's state with a read before writing again", attemptID)
	details := map[string]any{wire.DetailAttemptID: attemptID, wire.DetailAttemptState: "unknown"}
	switch {
	case errors.Is(err, client.ErrUnanswered):
		return nil, failure.Wrap(failure.Daemon, "the daemon gave no answer to this write; Slack may or may not have applied it",
			"do not rerun the command: "+check, err).WithDetails(details)
	case errors.Is(err, context.Canceled):
		return nil, failure.Wrap(failure.Canceled, "interrupted while the daemon handled this write; it continues without you",
			check, err).WithDetails(details)
	}
	return nil, err
}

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
