// Package sync is the `sync` command group: turn a login's synchronization
// on or off, and read its progress from the daemon.
package sync

import (
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Deps are the services the group uses; every field is called only inside a
// command body.
type Deps struct {
	Registry func() (*authreg.Manager, error)
	Daemon   func() (*client.Client, error)
}

const groupLong = `Synchronization copies a login's Slack history into the daemon's local
archive, newest first: identity, conversations, and users; the latest 30
days of every conversation the login is a member of, with threads; then their
full history; last, the history of public channels the login is not in, read
again every 24h by default because they get no live updates. Membership is
re-read every hour: a joined channel is hydrated like any member
conversation, a left public channel goes back to rescans, and a left private
channel keeps what is stored and stops. Every login syncs unless disabled. Reads and searches answer from the archive, so "sync status"
tells whether "no match" can mean "not synchronized that far yet".`

// NewGroup builds the sync command group.
func NewGroup(deps Deps) *cobra.Command {
	group := command.Group("sync", "Control and inspect archive synchronization", groupLong)
	group.AddCommand(
		newSetCmd(deps, true),
		newSetCmd(deps, false),
		newStatusCmd(deps),
	)
	return group
}

// Setting is the `sync enable` and `sync disable` document.
type Setting struct {
	Login  authreg.Summary      `json:"login"`
	Daemon command.DaemonReload `json:"daemon"`
}

func newSetCmd(deps Deps, enable bool) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "disable",
		Short: "Stop synchronizing a login",
		Long: `Stop synchronizing the login (--login, else the active login). The archive
keeps what it has, and commands still read it; nothing new arrives until
` + "`slack-cli sync enable`" + `. A local setting: no --consent-code.`,
		Args: cobra.NoArgs,
	}
	var rescan time.Duration
	if enable {
		cmd.Use, cmd.Short = "enable", "Synchronize a login"
		cmd.Long = `Synchronize the login (--login, else the active login): the daemon resumes
from the archive's checkpoints. Logins sync by default; this undoes
` + "`slack-cli sync disable`" + `. --unjoined-rescan sets how often unjoined public
channels, which get no live updates, are read again (default 24h, between
1h and 720h; the setting is kept until changed). A local setting: no
--consent-code.`
		cmd.Flags().DurationVar(&rescan, "unjoined-rescan", 0, "how often to re-read unjoined public channels, e.g. 12h")
	}
	command.Finite(cmd, "sync_setting", func(cmd *cobra.Command, _ []string) (any, error) {
		if cmd.Flags().Changed("unjoined-rescan") && !authreg.ValidUnjoinedRescan(rescan) {
			return nil, failure.New(failure.Usage,
				fmt.Sprintf("--unjoined-rescan %s is out of bounds", rescan),
				fmt.Sprintf("pass a period from %s to %s", authreg.FormatPeriod(authreg.MinUnjoinedRescan),
					authreg.FormatPeriod(authreg.MaxUnjoinedRescan)))
		}
		reg, err := deps.Registry()
		if err != nil {
			return nil, err
		}
		sum, _, err := reg.SetSync(cmd.Context(), command.Login(cmd), enable, rescan)
		if err != nil {
			return nil, err
		}
		return Setting{Login: sum, Daemon: command.Reload(cmd.Context(), deps.Daemon)}, nil
	})
	return cmd
}

func newStatusCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show each login's synchronization progress",
		Long: `Show synchronization progress for every login, or only --login. Per login:
  state       syncing, idle (caught up until live updates arrive), starting,
              disabled, expired, or blocked; the last three carry next_step
  phase       class being worked: bootstrap, window, full, unjoined
  tiers       member conversations with their latest 30 days stored (window)
              and stored back to the oldest message Slack returns (full),
              each as done/remaining; partial counts frozen conversations by
              reason (plan_limit: the workspace plan may hide older history;
              left_private: a private channel the login left);
              unjoined covers public channels the login is not in: history
              done/remaining, not_member (Slack refuses their history to a
              non-member; name, topic, and purpose only), rescan_every, and
              oldest_rescan_at (every channel's newest messages were read at
              or after it; change the period with sync enable
              --unjoined-rescan)
  messages    messages stored for the workspace
  oldest_ts   oldest Slack timestamp member coverage reaches
  last_error  most recent failure; units retry on their own with backoff
Needs the daemon running.`,
		Args: cobra.NoArgs,
	}
	command.Finite(cmd, "sync_status", func(cmd *cobra.Command, _ []string) (any, error) {
		c, err := deps.Daemon()
		if err != nil {
			return nil, err
		}
		path := wire.PathSyncStatus
		if login := command.Login(cmd); login != "" {
			path += "?" + url.Values{"login": {login}}.Encode()
		}
		var reply wire.SyncStatus
		if err := c.Do(cmd.Context(), client.Call{Method: http.MethodGet, Path: path}, &reply); err != nil {
			return nil, err
		}
		return reply, nil
	})
	return cmd
}
