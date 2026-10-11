package inbox

import (
	"net/http"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	inboxsvc "github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/spf13/cobra"
)

const consumeHelp = `Read returns immediately. Process the batch, then pass its ack_cursor unchanged
with inbox ack <name> --cursor <ack_cursor>. Reading never acknowledges work.
Repeat reads return the same batch_id, event identities, and ack_cursor until ack,
even after a restart or a filter/limit change. A crash before ack can cause duplicate
processing. Deduplicate by event_id when needed. Ack accepts one cursor, not item IDs;
it advances the whole examined range even if you use only some returned events.
An empty items array with ack_cursor still needs acknowledgement to advance past
excluded events. No ack_cursor means no new range was examined.

Reply: name, optional batch_id and ack_cursor, items[], and freshness[]. Each item
has event_id, event_type, recorded_at (local observation time), conversation, ts,
optional thread_ts, author_id, reaction, actor_id, and message. message is current
local state, not content at event time, and can change on a repeat read. A deleted
message has deleted: true; unavailable content omits message but keeps the reference.
Freshness describes referenced conversation coverage, not completeness of Slack
change history. Queue state is authoritative only for retained local observations.

A webhook attachment blocks read and ack; remove it first. Administrative inbox
commands remain available. Reset, delete/recreate, purge, and mode changes invalidate
old acknowledgement cursors. Duplicate ack is safe and never consumes a later batch.`

func consume(d Deps, op string) *cobra.Command {
	var cursor string
	limit := 100
	cmd := &cobra.Command{Use: op + " <name>", Args: cobra.ExactArgs(1), Short: "Read a durable batch without acknowledging it", Long: consumeHelp}
	kind, path := "inbox_batch", wire.InboxReadPath
	if op == "ack" {
		kind, path = "inbox_acknowledged", wire.InboxAckPath
		cmd.Short = "Acknowledge one examined range"
		cmd.Long += "\n\nAck reply: name, acknowledged: true, cursor (current reusable position)."
		cmd.Flags().StringVar(&cursor, "cursor", "", "ack_cursor returned by inbox read; required")
	} else {
		cmd.Flags().IntVar(&limit, "limit", 100, "maximum matching events in a new batch (1–1000); pending batches are unchanged")
	}
	command.Finite(cmd, kind, func(cmd *cobra.Command, args []string) (any, error) {
		q := wire.InboxRequest{Name: args[0], Cursor: cursor}
		if op == "read" {
			if limit < 1 || limit > wire.MaxLimit {
				return nil, command.UsageError(cmd, "--limit must be between 1 and 1000")
			}
			q.Limit = limit
		}
		if err := inboxsvc.Validate(op, q); err != nil {
			return nil, err
		}
		c, err := d.Daemon()
		if err != nil {
			return nil, err
		}
		call := client.Call{Method: http.MethodPost, Path: path, Body: q, Login: command.Login(cmd)}
		if op == "ack" {
			var reply wire.InboxAcknowledged
			err = c.Do(cmd.Context(), call, &reply)
			return reply, err
		}
		var reply wire.InboxBatch
		err = c.Do(cmd.Context(), call, &reply)
		return reply, err
	})
	return cmd
}
