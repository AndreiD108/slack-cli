// Package watch is the watch command: a stream of one login's live changes
// from the daemon's event bus.
package watch

import (
	"encoding/json"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/config"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/output"
)

const long = `Stream one login's live Slack changes as NDJSON, one record per line,
until interrupted (SIGINT or SIGTERM) or the stream ends. Each event arrives
after the local archive stored it. Watching opens no Slack connection.
A watch starts from now, with no replay: read earlier changes with
` + "`slack-cli messages history`" + ` and ` + "`slack-cli threads replies`" + `.
Requires sync for the login (` + "`slack-cli sync enable`" + `).

Filters, all optional and combinable:
  --conversation <id|name>   repeatable; an id, name, #name, or @member for
                             a DM, naming exactly one stored conversation
  --thread <conversation>:<thread_ts>   repeatable; the parent message, its
                             replies, and reactions on them
  --kinds <list>             comma-separated subset of messages, replies,
                             reactions, membership, conversation, users
                             (default: all)
An event matches when it is in any --conversation or --thread. Neither
flag watches the whole workspace, which is noisy.

Records, by "kind":
  subscribed     first line: login, workspace, team_id, feed_live, and
                 filter (conversations resolved to ids). feed_live false:
                 events start once the feed connects (see sync status)
  event          type (Slack's event type or message subtype, e.g. message,
                 message_changed, reaction_added), group (its --kinds
                 value), conversation, thread_ts (the parent, for replies),
                 ts, and one of: message (for a change about a message: the
                 stored message after the change, with the fields
                 ` + "`messages get`" + ` returns; deleted true for a deletion;
                 reactions as they are now for reaction events) or member
                 (the member id a membership or users event is about)
  gap            events are missing here. reason overflow: this reader fell
                 behind and dropped events (dropped, from_ts, to_ts).
                 reason feed_disconnected: the live feed dropped at "at";
                 changes until it reconnects never arrive. Either way, read
                 ` + "`messages history --since <from_ts or at>`" + ` later:
                 the daemon refetches the range after it reconnects
  login_expired  last line; the command then fails with class auth
  closed         last line; reason daemon_stopped, sync_disabled,
                 login_removed, login_replaced, login_blocked, or
                 archive_purge (sync enable --purge is running); the
                 command then fails with that class and next_step`

// Deps are the services the command uses; called only inside its body.
type Deps struct {
	Daemon func() (*client.Client, error)
}

// NewCommand builds `watch`.
func NewCommand(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "watch",
		Short: "Stream live changes as NDJSON",
		Long:  long,
		Args:  cobra.NoArgs,
	}
	var q wire.WatchQuery
	var threads []string
	cmd.Flags().StringArrayVar(&q.Conversations, "conversation", nil, "conversation id or name; repeatable")
	cmd.Flags().StringArrayVar(&threads, "thread", nil, "<conversation>:<thread_ts>; repeatable")
	cmd.Flags().StringSliceVar(&q.Kinds, "kinds", nil, "comma-separated kinds to keep (default: all)")
	command.Stream(cmd, func(cmd *cobra.Command, _ []string, w *output.StreamWriter) error {
		for _, raw := range threads {
			t, err := wire.ParseWatchThread(raw)
			if err != nil {
				return err
			}
			q.Threads = append(q.Threads, t)
		}
		v := q.Values()
		if _, err := wire.ParseWatchQuery(v); err != nil {
			return err
		}
		c, err := deps.Daemon()
		if err != nil {
			return err
		}
		path := wire.PathWatch
		if len(v) > 0 {
			path += "?" + v.Encode()
		}
		var end error
		err = c.Stream(cmd.Context(), client.Call{Method: http.MethodGet, Path: path, Login: command.Login(cmd)},
			func(line []byte) error {
				var head struct {
					Kind string `json:"kind"`
				}
				if json.Unmarshal(line, &head) != nil {
					return failure.New(failure.Daemon, "daemon sent a watch record that does not decode",
						"the CLI and daemon builds differ; "+config.RestartStep())
				}
				if err := w.Forward(line); err != nil {
					return err
				}
				if head.Kind != wire.WatchLoginExpired && head.Kind != wire.WatchClosed {
					return nil
				}
				var rec wire.WatchEndRecord
				if json.Unmarshal(line, &rec) != nil {
					return failure.New(failure.Daemon, "daemon sent a watch record that does not decode",
						"the CLI and daemon builds differ; "+config.RestartStep())
				}
				if head.Kind == wire.WatchLoginExpired {
					end = ended(failure.Auth, rec)
				} else {
					end = ended(closedClass[rec.Reason], rec)
				}
				return nil
			})
		switch {
		case err != nil:
			return err
		case end != nil:
			return end
		}
		return failure.New(failure.Daemon, "the daemon ended the watch stream without a closing record",
			"rerun `slack-cli watch`; if the daemon is gone, "+config.StartStep())
	})
	return cmd
}

// closedClass maps a closed reason to the failure the command exits with.
var closedClass = map[string]failure.Class{
	wire.ClosedDaemonStopped: failure.Daemon,
	wire.ClosedSyncDisabled:  failure.Conflict,
	wire.ClosedLoginRemoved:  failure.NotFound,
	wire.ClosedLoginReplaced: failure.Conflict,
	wire.ClosedLoginBlocked:  failure.Auth,
	wire.ClosedArchivePurge:  failure.Daemon,
}

func ended(class failure.Class, rec wire.WatchEndRecord) error {
	if class == "" {
		class = failure.Daemon
	}
	if rec.Message == "" {
		rec.Message = "the watch stream ended"
	}
	if rec.NextStep == "" {
		rec.NextStep = "rerun `slack-cli watch`"
	}
	return failure.New(class, rec.Message, rec.NextStep).WithDetails(map[string]any{"login": rec.Login, "reason": rec.Reason})
}
