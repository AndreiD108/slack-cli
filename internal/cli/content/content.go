// Package content holds the content command groups: conversations, members,
// messages, threads, reactions, and attempts. Reads answer from the daemon's
// local archive and never from Slack; writes go to Slack through the daemon
// behind the consent code.
package content

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Deps are the services the groups use; every field is called only inside a
// command body.
type Deps struct {
	Daemon func() (*client.Client, error)
}

// NewGroups builds the conversations, members, messages, threads, reactions,
// and attempts groups.
func NewGroups(deps Deps) []*cobra.Command {
	return []*cobra.Command{
		conversationsGroup(deps), membersGroup(deps), messagesGroup(deps), threadsGroup(deps),
		reactionsGroup(deps), attemptsGroup(deps),
	}
}

// readsHelp ends every read leaf's help.
const readsHelp = `

Reads answer from the daemon's local archive, never from Slack, and do not
wait for synchronization: a scope still syncing returns what is stored now.
--login picks the login (default: the active one); an expired login fails
with class auth and names ` + "`slack-cli auth login <workspace>`" + `.

freshness: one block per scope the reply answers from.
  scope            conversation, thread, conversations, or members
  state            current: matches Slack and live updates are applied;
                   hydrating: history still being fetched; stale: may have
                   changed since last refreshed (live feed off or down);
                   gap: a known missing range awaits reconciliation;
                   partial: frozen, see reason
  reason           left_private, not_member, or plan_limit
  oldest_ts        how far back stored history reaches
  older_remaining  false once Slack has nothing older than oldest_ts: an
                   older message missing here does not exist
  newest_ts        stored history is complete up to here (history, live
                   events, or reconciliation; may be newer than any message)
  reconciled_at    last reconciliation with Slack
  gap_pending      a known gap is open
  gap_before       {from, to}: a past outage whose edits, deletes, and
                   reactions on older messages may be missing; kept even
                   when state is current
  partial_by_design, rescanned_at   an unjoined public channel: no live
                   updates, re-read periodically
  replies_pending  the thread has replies not fetched yet
  listed_at        when the last full directory read from Slack started;
                   current only when it started while the live feed was up
"No match" in a scope that is not current can mean "not stored yet".`

// get sends a GET for the command's login and decodes the reply into out.
func get(cmd *cobra.Command, deps Deps, path string, v url.Values, out any) error {
	c, err := deps.Daemon()
	if err != nil {
		return err
	}
	if len(v) > 0 {
		path += "?" + v.Encode()
	}
	return c.Do(cmd.Context(), client.Call{Method: http.MethodGet, Path: path, Login: command.Login(cmd)}, out)
}

// listFlags registers --limit and --cursor.
func listFlags(cmd *cobra.Command, limit *int, cursor *string, def int) {
	cmd.Flags().IntVar(limit, "limit", def, fmt.Sprintf("items per page, 1 to %d", wire.MaxLimit))
	cmd.Flags().StringVar(cursor, "cursor", "", "next_cursor from the previous page of the same command and arguments")
	cmd.PreRunE = func(cmd *cobra.Command, _ []string) error {
		if *limit < 1 || *limit > wire.MaxLimit {
			return command.UsageError(cmd, fmt.Sprintf("--limit %d is not from 1 to %d", *limit, wire.MaxLimit))
		}
		return nil
	}
}

// optBool is a tri-state flag: unset does not filter.
func optBool(cmd *cobra.Command, name string) *bool {
	if !cmd.Flags().Changed(name) {
		return nil
	}
	v, _ := cmd.Flags().GetBool(name)
	return &v
}

var slackTS = regexp.MustCompile(`^(\d{10})(?:\.(\d{1,6}))?$`)

// parseTime turns a --since/--until value into a Slack timestamp with six
// fraction digits, as stored ts compare as text: a Slack ts, RFC 3339, or a
// YYYY-MM-DD date (UTC; endOfDay for an inclusive upper bound).
func parseTime(cmd *cobra.Command, flag, value string, endOfDay bool) (string, error) {
	if value == "" {
		return "", nil
	}
	if m := slackTS.FindStringSubmatch(value); m != nil {
		return m[1] + "." + m[2] + strings.Repeat("0", 6-len(m[2])), nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return tsOf(t), nil
	}
	if d, err := time.Parse(time.DateOnly, value); err == nil {
		if endOfDay {
			d = d.Add(24*time.Hour - time.Microsecond)
		}
		return tsOf(d), nil
	}
	return "", failure.New(failure.Usage, fmt.Sprintf("--%s %q is not a time", flag, value),
		fmt.Sprintf("pass a Slack ts (1712345678.123456), RFC 3339 (2026-04-05T10:00:00Z), or a date (2026-04-05); see `%s --help`",
			cmd.CommandPath()))
}

func tsOf(t time.Time) string {
	us := t.UnixMicro()
	return strconv.FormatInt(us/1e6, 10) + fmt.Sprintf(".%06d", us%1e6)
}

// fetch GETs path for the command's login and returns the decoded reply.
func fetch[T any](cmd *cobra.Command, deps Deps, path string, v url.Values) (any, error) {
	var reply T
	if err := get(cmd, deps, path, v, &reply); err != nil {
		return nil, err
	}
	return reply, nil
}
