// Package content holds the content command groups: conversations, members,
// messages, threads, reactions, and attempts. Reads answer from the daemon's
// local archive and never from Slack; writes go to Slack through the daemon
// behind the consent code.
package content

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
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
