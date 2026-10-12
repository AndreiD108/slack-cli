package command

import (
	"context"
	"crypto/rand"
	"encoding/base32"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Daemon returns a client of the running daemon.
type Daemon func() (*client.Client, error)

// ReadsHelp ends every read leaf's help.
const ReadsHelp = `

Reads answer from the daemon's local archive, never from Slack, and do not
wait for synchronization: a scope still syncing returns what is stored now.
--login picks the login (default: the active one); an expired login fails
with class auth and names ` + "`slack-cli auth login <workspace>`" + `.

freshness: one block per scope the reply answers from.
  scope            conversation, thread, conversations, members, saved,
                   read_markers, sections, or drafts
  state            current: matches Slack and live updates are applied;
                   hydrating: history still being fetched; stale: may have
                   changed since last refreshed (live feed off or down);
                   gap: a range awaits reconciliation (not in search);
                   partial: frozen, see reason
  reason           left_private, not_member, or plan_limit
  oldest_ts        how far back stored history reaches
  older_remaining  false once Slack returns nothing older than oldest_ts;
                   with reason plan_limit, older history may still exist
                   but is out of reach
  history_floor_ts set when the login's history cap stopped the history at
                   oldest_ts: older messages exist on Slack but are outside
                   the configured history days; a human raises it with
                   sync enable --history-days
  newest_ts        stored history is complete up to here (history, live
                   events, or reconciliation; may be newer than any message)
  reconciled_at    last reconciliation with Slack
  gap_pending      a recovery gap is open (omitted by search)
  partial_by_design, rescanned_at   an unjoined public channel: no live
                   updates, re-read periodically
  replies_pending  the thread has replies not fetched yet
  listed_at        when the last full read of a directory (conversations,
                   members) or resource (saved, read_markers, sections) from
                   Slack started; current only when it started while the
                   live feed was up
Draft freshness: polls every 30 seconds. current means a complete recent
poll while connected; hydrating means the first poll is in progress; stale
means incomplete, overdue, failed, or disconnected. A local write does not
make the whole draft listing current. listed_at is the full poll start.
"No match" in a scope that is not current can mean "not stored yet".`

// WritesHelp ends every mutation leaf's help; a group adds what
// local_pending means for its writes.
const WritesHelp = `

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
details.observed holds what Slack returned.`

// WriteTimeout outlasts the daemon's own bound on a mutation, so the CLI
// gets the recorded outcome rather than timing out first.
const WriteTimeout = 2 * time.Minute

// WriteFlags registers the consent code and --attempt-id on a mutation.
func WriteFlags(cmd *cobra.Command) *string {
	RequireConsent(cmd)
	return AttemptFlag(cmd)
}

// AttemptFlag registers replay protection without granting a consent exemption.
func AttemptFlag(cmd *cobra.Command) *string {
	return cmd.Flags().String("attempt-id", "", "reuse an earlier attempt's id to get its recorded outcome; default a new id")
}

// AttemptOr returns the --attempt-id value, or a fresh random id.
func AttemptOr(flag *string) string {
	if *flag != "" {
		return *flag
	}
	b := make([]byte, 15)
	_, _ = rand.Read(b)
	return strings.ToLower(base32.StdEncoding.EncodeToString(b))
}

// Write POSTs a mutation for the command's login with its consent code and
// returns the decoded reply. A failure after the request may have reached
// the daemon names the attempt, since Slack may have applied it.
func Write[T any](cmd *cobra.Command, daemon Daemon, path, attemptID string, body any) (any, error) {
	return WriteWithin[T](cmd, daemon, path, attemptID, body, WriteTimeout)
}

// WriteWithin is Write with its own wait for the daemon's reply.
func WriteWithin[T any](cmd *cobra.Command, daemon Daemon, path, attemptID string, body any, timeout time.Duration) (any, error) {
	c, err := daemon()
	if err != nil {
		return nil, err
	}
	var reply T
	err = c.Do(cmd.Context(), client.Call{
		Method: http.MethodPost, Path: path, Body: body, Timeout: timeout,
		ConsentCode: ConsentCode(cmd), Login: Login(cmd),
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

// Post sends a bodiless POST for the command's login and returns the decoded
// reply: a local setting change, not a Slack write, so no consent code or
// attempt id travels with it.
func Post[T any](cmd *cobra.Command, daemon Daemon, path string, v url.Values) (any, error) {
	c, err := daemon()
	if err != nil {
		return nil, err
	}
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	var reply T
	if err := c.Do(cmd.Context(), client.Call{Method: http.MethodPost, Path: path, Login: Login(cmd)}, &reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// Get sends a GET for the command's login and decodes the reply into out.
func Get(cmd *cobra.Command, daemon Daemon, path string, v url.Values, out any) error {
	c, err := daemon()
	if err != nil {
		return err
	}
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	return c.Do(cmd.Context(), client.Call{Method: http.MethodGet, Path: path, Login: Login(cmd)}, out)
}

// Fetch GETs path for the command's login and returns the decoded reply.
func Fetch[T any](cmd *cobra.Command, daemon Daemon, path string, v url.Values) (any, error) {
	var reply T
	if err := Get(cmd, daemon, path, v, &reply); err != nil {
		return nil, err
	}
	return reply, nil
}

// ListFlags registers --limit and --cursor and checks the limit's range.
func ListFlags(cmd *cobra.Command, limit *int, cursor *string, def int) {
	cmd.Flags().IntVar(limit, "limit", def, fmt.Sprintf("items per page, 1 to %d", wire.MaxLimit))
	cmd.Flags().StringVar(cursor, "cursor", "", "next_cursor from the previous page of the same command and arguments")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		if *limit < 1 || *limit > wire.MaxLimit {
			return UsageError(cmd, fmt.Sprintf("--limit %d is not from 1 to %d", *limit, wire.MaxLimit))
		}
		return nil
	}
}
