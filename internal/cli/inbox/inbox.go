// Package inbox builds local subscription management commands.
package inbox

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	inboxsvc "github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Deps supplies a client only when a command runs.
type Deps struct{ Daemon command.Daemon }

const help = `Named inboxes are independent subscriptions over the permanent local change
journal, not message folders. All operations use the active or --login identity,
require the running daemon, and never contact Slack. Only webhook set needs consent.
Deleting an inbox leaves archived messages, journal entries, and other inboxes intact.
History begins when this archive started recording; it cannot reconstruct missed
changes or historical message versions. Events refer to messages' current state.

Reply: inbox (list: items[]) contains name, event_types, cursor (acknowledged
position), start (requested and effective start, cursor, optional adjustment),
recording_started_at, generation, created_at, updated_at, last_collected_at,
last_acknowledged_at, pending_count, delivery_mode, and delivery_state.
Operational timestamps are null until the operation occurs. pending_count counts
matching unacknowledged changes, not messages. Each edit or reaction is a change.
Position cursors can start another inbox for the same archive and team/user;
they are not acknowledgement tokens. Subscription state survives daemon restarts
and credential renewal; a workspace purge removes it and invalidates its cursors.
An age purge (sync enable --purge) clears a pending batch that lost a message;
the next read builds a new one.`

const startHelp = `

Without a start option, start with changes recorded after this command.
--since and --cursor are mutually exclusive. Dates mean midnight UTC; RFC 3339
accepts Z or an explicit offset; Unix seconds and Slack timestamps mean UTC.
--since uses when this daemon recorded each change, not the message's original Slack timestamp.
A start before recording began clamps visibly: start.adjustment is
clamped_to_recording_start, with requested_at and effective_at. The returned
start.cursor is the effective starting position.`

// NewGroup returns the inbox command group.
func NewGroup(d Deps) *cobra.Command {
	group := command.Group("inbox", "Manage local change subscriptions", help)
	for _, op := range []string{"create", "list", "get", "update", "reset", "delete"} {
		group.AddCommand(leaf(d, op))
	}
	group.AddCommand(consume(d, "read"), consume(d, "ack"), webhook(d))
	return group
}

func leaf(d Deps, op string) *cobra.Command {
	var since, cursor string
	var kinds []string
	use := op + " <name>"
	argc := 1
	if op == "list" {
		use = op
		argc = 0
	}
	descriptions := map[string]string{"create": "Create an independent subscription", "list": "List this identity's inboxes", "get": "Inspect an inbox and queue depth", "update": "Change event selection without resetting progress", "reset": "Reposition an inbox and invalidate outstanding acknowledgement state", "delete": "Delete only this subscription"}
	cmd := &cobra.Command{Use: use, Short: descriptions[op], Args: cobra.ExactArgs(argc), Long: descriptions[op] + ".\n\n" + help}
	if op == "create" || op == "reset" {
		cmd.Long += startHelp
		cmd.Flags().StringVar(&since, "since", "", "start at local recording time")
		cmd.Flags().StringVar(&cursor, "cursor", "", "position cursor from an inbox reply; not with --since")
	}
	if op == "create" || op == "update" {
		cmd.Flags().StringSliceVar(&kinds, "event-type", nil, "repeat or comma-separate: message_created,message_edited,message_deleted,reaction_added,reaction_removed; create defaults to all")
		cmd.Long += "\n\nSelection changes affect future batches, never an already presented pending batch."
	}
	kind := "inbox"
	if op == "list" {
		kind = "inboxes"
	}
	if op == "delete" {
		kind = "inbox_deleted"
		cmd.Long += "\n\nReply: name and deleted: true."
	}
	command.Finite(cmd, kind, func(cmd *cobra.Command, args []string) (any, error) {
		q := wire.InboxRequest{Cursor: cursor, EventTypes: kinds}
		if argc == 1 {
			q.Name = args[0]
		}
		if cmd.Flags().Changed("event-type") && q.EventTypes == nil {
			q.EventTypes = []string{}
		}
		if cmd.Flags().Changed("since") && since == "" || cmd.Flags().Changed("cursor") && cursor == "" {
			return nil, command.UsageError(cmd, "start option cannot be empty")
		}
		if since != "" {
			canonical, err := command.ParseTime(cmd, "since", since, false)
			if err != nil {
				return nil, err
			}
			sec, frac, _ := strings.Cut(canonical, ".")
			seconds, err := strconv.ParseInt(sec, 10, 64)
			if err != nil {
				return nil, err
			}
			micros, err := strconv.ParseInt(frac, 10, 64)
			if err != nil {
				return nil, err
			}
			q.Since = time.Unix(seconds, micros*1000).UTC().Format(time.RFC3339Nano)
		}
		if err := inboxsvc.Validate(op, q); err != nil {
			return nil, err
		}
		path := "/v1/inbox/" + op
		if op == "list" {
			return command.Fetch[wire.InboxesReply](cmd, d.Daemon, path, nil)
		}
		if op == "get" {
			return command.Fetch[wire.InboxReply](cmd, d.Daemon, path, url.Values{"name": {q.Name}})
		}
		c, err := d.Daemon()
		if err != nil {
			return nil, err
		}
		call := client.Call{Method: http.MethodPost, Path: path, Body: q, Login: command.Login(cmd)}
		if op == "delete" {
			var reply wire.InboxDeleted
			err = c.Do(cmd.Context(), call, &reply)
			return reply, err
		}
		var reply wire.InboxReply
		err = c.Do(cmd.Context(), call, &reply)
		return reply, err
	})
	return cmd
}
