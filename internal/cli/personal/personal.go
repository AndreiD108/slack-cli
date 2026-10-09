// Package personal holds the login's organization command groups: saved
// (Slack's Later list), reminders, read (read markers), and sections
// (sidebar). Reads answer from the daemon's local archive; writes go to Slack
// through the daemon behind the consent code.
package personal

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

// NewGroups builds the saved, reminders, read, and sections groups.
func NewGroups(deps Deps) []*cobra.Command {
	return []*cobra.Command{savedGroup(deps), remindersGroup(deps), readGroup(deps), sectionsGroup(deps)}
}

// writesHelp ends every organization mutation leaf's help.
const writesHelp = `
A reply with local_pending true: Slack applied the write but the local
archive did not take it yet; it arrives with the live event or the next
refresh of the resource (` + "`slack-cli sync status`" + `). Rerunning with
--attempt-id returns the recorded reply without updating the archive.
A method Slack refuses for a browser session fails with class remote and
details.unsupported true, naming details.slack_method.`

// itemFields describes a Later item record.
const itemFields = `type (message or reminder), id (a reminder's id, input to reminders
complete/delete), conversation and ts (a saved message: input to saved
complete/remove and messages get), state (open, completed, archived), text
(a reminder's text), permalink, created_at/created_unix, due_at/due_unix
(reminder time), completed_at/completed_unix; times are RFC 3339 UTC and
Unix seconds, absent when unset`

// sectionFields describes a section record.
const sectionFields = `id (input to the other sections commands), name, type (standard: the
login's own section; any other type is Slack's built-in section, which
cannot be renamed, moved, or deleted), emoji, conversations (ids, in
Slack's order), conversations_truncated (Slack listed only the first page)`

var tsPattern = regexp.MustCompile(`^(\d{10})(?:\.(\d{1,6}))?$`)

// normTS pads a Slack ts argument to six fraction digits.
func normTS(cmd *cobra.Command, name, value string) (string, error) {
	m := tsPattern.FindStringSubmatch(value)
	if m == nil {
		return "", failure.New(failure.Usage, fmt.Sprintf("%s %q is not a Slack ts", name, value),
			fmt.Sprintf("pass the ts field of a message, e.g. 1712345678.123456; see `%s --help`", cmd.CommandPath()))
	}
	return m[1] + "." + m[2] + strings.Repeat("0", 6-len(m[2])), nil
}

// parseAt turns a time flag into Unix seconds: RFC 3339 or Unix seconds.
func parseAt(cmd *cobra.Command, flag, value string) (int64, error) {
	if n, err := strconv.ParseInt(value, 10, 64); err == nil && n > 0 {
		return n, nil
	}
	if t, err := time.Parse(time.RFC3339, value); err == nil {
		return t.Unix(), nil
	}
	return 0, failure.New(failure.Usage, fmt.Sprintf("--%s %q is not a time", flag, value),
		fmt.Sprintf("pass RFC 3339 (2026-04-05T10:00:00Z) or Unix seconds (1775383200); see `%s --help`", cmd.CommandPath()))
}
