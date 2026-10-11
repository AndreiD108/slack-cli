package inbox

import (
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	inboxsvc "github.com/AndreiD108/slack-cli/internal/inbox"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const webhookHelp = `One approved HTTP endpoint consumes an inbox instead of CLI read/ack. An attached
webhook, even paused, blocks pull consumption; remove it to return to manual mode.
set needs --consent-code once to authorize the destination and optional bearer.
Background deliveries, pause, resume and remove need no code and never call Slack.
set replaces all settings; omitting --bearer-file removes authentication.
Use HTTPS except for loopback HTTP. Redirects are not followed. Keep secrets out
of URLs; bearer files are encrypted at rest and never returned in status.

Deliver when --batch-size selected events are ready or the first selected event
has waited --max-wait since local recording. No empty heartbeat is sent. Excluded
history advances internally. Selection changes affect only future batches.

Receiver protocol: POST application/json with schema "slack-cli/v1", kind
"inbox_batch", name, batch_id, ack_cursor, items, and freshness. Acknowledge only
after processing or durably accepting the batch. Return a 2xx application/json
body such as {"ack_cursor":"<exact received ack_cursor>"}. Missing, mismatched or
malformed acknowledgements do not consume anything. Requests time out after 15s.

Delivery is at least once: deduplicate by batch_id. One request runs per inbox.
Retries preserve payload bytes, including frozen current content, across restart.
Retry bases: 5,10,20,40,80,160,300 seconds, then 300 repeatedly; each delay is
50–100% of its base. A longer valid Retry-After wins. Retries have no attempt cap.
Pause preserves pending work and backoff; resume continues the approved endpoint.
Replacement/removal cancels the old request and fences its response, but cannot
undo effects the old receiver already performed. Removing preserves the batch
identity and membership while replacing its acknowledgement cursor.

Reply: inbox, as in inbox get. webhook contains url, batch_size, max_wait_seconds,
paused, authenticated, last_delivered_at, last_failure, attempt_count and
next_retry_at. No bearer, payload, consent code or Slack credentials appear.`

func webhook(d Deps) *cobra.Command {
	group := command.Group("webhook", "Configure inbox HTTP delivery", webhookHelp)
	for _, op := range []string{"set", "remove", "pause", "resume"} {
		var destination, bearerFile string
		size := 100
		wait := 30 * time.Second
		cmd := &cobra.Command{Use: op + " <name>", Short: map[string]string{"set": "Approve or replace a destination", "remove": "Return to CLI pull consumption", "pause": "Pause delivery without losing work", "resume": "Continue the approved destination"}[op], Args: cobra.ExactArgs(1), Long: webhookHelp}
		if op == "set" {
			command.RequireConsent(cmd)
			cmd.Flags().StringVar(&destination, "url", "", "HTTPS destination; HTTP allowed only on loopback")
			cmd.Flags().StringVar(&bearerFile, "bearer-file", "", "read optional bearer secret from file or - for stdin; never returned")
			cmd.Flags().IntVar(&size, "batch-size", 100, "selected events per batch, 1 to 1000")
			cmd.Flags().DurationVar(&wait, "max-wait", 30*time.Second, "maximum wait since first selected event; positive whole seconds")
		}
		command.Finite(cmd, "inbox", func(cmd *cobra.Command, args []string) (any, error) {
			q := wire.InboxWebhookRequest{Name: args[0]}
			if op == "set" {
				if wait <= 0 || wait%time.Second != 0 {
					return nil, command.UsageError(cmd, "--max-wait must be positive whole seconds")
				}
				q.URL, q.BatchSize, q.MaxWaitSeconds = destination, size, int(wait/time.Second)
				if bearerFile != "" {
					r := cmd.InOrStdin()
					if bearerFile != "-" {
						f, err := os.Open(bearerFile)
						if err != nil {
							return nil, command.UsageError(cmd, "cannot open bearer file")
						}
						defer func() { _ = f.Close() }()
						r = f
					}
					data, err := io.ReadAll(io.LimitReader(r, 8193))
					if err != nil || len(data) > 8192 {
						return nil, command.UsageError(cmd, "cannot read bearer secret (maximum 8192 bytes)")
					}
					q.Bearer = strings.TrimRight(string(data), "\r\n")
					if q.Bearer == "" {
						return nil, command.UsageError(cmd, "bearer file is empty")
					}
				}
			}
			if err := inboxsvc.ValidateWebhook(op, q); err != nil {
				return nil, err
			}
			c, err := d.Daemon()
			if err != nil {
				return nil, err
			}
			var reply wire.InboxReply
			err = c.Do(cmd.Context(), client.Call{Method: http.MethodPost, Path: wire.InboxWebhookPath + op, Body: q, Login: command.Login(cmd), ConsentCode: command.ConsentCode(cmd)}, &reply)
			return reply, err
		})
		group.AddCommand(cmd)
	}
	return group
}
