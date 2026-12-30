// Package sync is the `sync` command group: turn a login's synchronization
// on or off, and read its progress from the daemon.
package sync

import (
	"bytes"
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
	"github.com/AndreiD108/slack-cli/internal/output"
)

// Deps are the services the group uses; every field is called only inside a
// command body.
type Deps struct {
	Registry func() (*authreg.Manager, error)
	Daemon   func() (*client.Client, error)
}

const groupLong = `Every login syncs on its own unless disabled; agents never need to start or
wait for it. Reads and searches answer from what the archive holds now, so
check ` + "`sync status`" + ` (or a reply's freshness) before treating "no match" as
"does not exist".

Order: conversations and users first; then history in layers back from
now (7 days, 30 days, then deeper layers down to the history floor), with
threads. Each layer finishes DMs and group DMs before channels, one page per
conversation in turn. Last, public channels the login is not in, which get
no live updates and are read again every 24h by default. Membership changes are picked up within
the hour: a joined channel is fetched like any member conversation, and a
left private channel keeps what is stored.`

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
	Purge  *wire.SyncPurge      `json:"purge,omitempty"`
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
	var set authreg.SyncSettings
	if enable {
		cmd.Use, cmd.Short = "enable", "Synchronize a login"
		cmd.Long = `Synchronize the login (--login, else the active login): the daemon resumes
from the archive's checkpoints. Logins sync by default; this undoes
` + "`slack-cli sync disable`" + `. Settings are kept until changed. A local setting:
--consent-code only with --purge.

--unjoined-rescan sets how often unjoined public channels, which get no live
updates, are read again (default 24h, between 1h and 720h).

--history-days sets how far back history is fetched, counted from the login's
first login (default 60, between 60 and 9999; the floor is fixed, not
rolling). Raising it fetches the older messages down to the new floor;
lowering it only moves the floor; nothing stored is deleted without --purge. Replies with
older_remaining true and history_floor_ts are below this setting.

--unjoined-history-days overrides --history-days for public channels the
login is not in (between 0 and 9999); DMs, group DMs, and joined channels
keep --history-days. Unset, they follow --history-days.
0 reads no history of unjoined channels; what is stored stays without --purge.
--clear-unjoined-history-days removes the override.
The reply's login.effective_unjoined_history_days is what applies.` + purgeHelp
		command.RequireConsent(cmd)
		cmd.Flags().Bool(purgeFlag, false, "delete stored messages below the history floors, then compact; needs --consent-code")
		cmd.Flags().DurationVar(&set.UnjoinedRescan, "unjoined-rescan", 0, "how often to re-read unjoined public channels, e.g. 12h")
		cmd.Flags().Int64Var(&set.HistoryDays, "history-days", 0, "days of history before the first login to fetch, e.g. 365")
		cmd.Flags().Int64("unjoined-history-days", 0, "days of history to fetch for unjoined public channels, e.g. 30; 0 for none")
		cmd.Flags().BoolVar(&set.ClearUnjoinedHistoryDays, "clear-unjoined-history-days", false,
			"remove the unjoined override so unjoined channels follow --history-days")
	}
	command.Finite(cmd, "sync_setting", func(cmd *cobra.Command, _ []string) (any, error) {
		if enable {
			if err := unjoinedDays(cmd, &set); err != nil {
				return nil, err
			}
		}
		if cmd.Flags().Changed("unjoined-rescan") && !authreg.ValidUnjoinedRescan(set.UnjoinedRescan) {
			return nil, failure.New(failure.Usage,
				fmt.Sprintf("--unjoined-rescan %s is out of bounds", set.UnjoinedRescan),
				fmt.Sprintf("pass a period from %s to %s", authreg.FormatPeriod(authreg.MinUnjoinedRescan),
					authreg.FormatPeriod(authreg.MaxUnjoinedRescan)))
		}
		if cmd.Flags().Changed("history-days") && !authreg.ValidHistoryDays(set.HistoryDays) {
			return nil, failure.New(failure.Usage,
				fmt.Sprintf("--history-days %d is out of bounds", set.HistoryDays),
				fmt.Sprintf("pass a number of days from %d to %d", authreg.MinHistoryDays, authreg.MaxHistoryDays))
		}
		purging := false
		if enable {
			var err error
			if purging, err = purgeArgs(cmd, deps); err != nil {
				return nil, err
			}
		}
		reg, err := deps.Registry()
		if err != nil {
			return nil, err
		}
		sum, _, err := reg.SetSync(cmd.Context(), command.Login(cmd), enable, set)
		if err != nil {
			return nil, err
		}
		out := Setting{Login: sum, Daemon: command.Reload(cmd.Context(), deps.Daemon)}
		if purging {
			if out.Purge, err = purge(cmd, deps, out.Daemon); err != nil {
				return nil, err
			}
		}
		return out, nil
	})
	return cmd
}

// unjoinedDays checks the unjoined override flags and copies a set value
// into set.
func unjoinedDays(cmd *cobra.Command, set *authreg.SyncSettings) error {
	if !cmd.Flags().Changed("unjoined-history-days") {
		return nil
	}
	if set.ClearUnjoinedHistoryDays {
		return failure.New(failure.Usage, "--unjoined-history-days and --clear-unjoined-history-days contradict each other",
			"rerun with only one of them")
	}
	days, err := cmd.Flags().GetInt64("unjoined-history-days")
	if err != nil {
		return err
	}
	if !authreg.ValidUnjoinedHistoryDays(days) {
		return failure.New(failure.Usage,
			fmt.Sprintf("--unjoined-history-days %d is out of bounds", days),
			fmt.Sprintf("pass a number of days from 0 to %d", authreg.MaxHistoryDays))
	}
	set.UnjoinedHistoryDays = &days
	return nil
}

func newStatusCmd(deps Deps) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "status",
		Short: "Show each login's synchronization progress",
		Long: `Show synchronization progress for every login, or only --login. Per login:
  state       syncing, idle (caught up until live updates arrive), starting,
              disabled, expired, or blocked; the last three carry next_step
  phase       class being worked: bootstrap, reconcile, repair, history,
              refresh
  tiers       segments: member history layers, newest first; each has
              until_days and done/remaining member conversations stored back
              that far; the last ends at the history floor (its until_days
              is history_days) and counts conversations stored back to the
              oldest message Slack returns or to the floor; partial counts
              frozen conversations by
              reason (plan_limit: the workspace plan may hide older history;
              left_private: a private channel the login left;
              not_found: Slack no longer has it, its stored history stays);
              repair appears while a feed outage is owed its repair pass
              (the reconciliation stored only what was posted during it;
              the repair re-reads, from local midnight 2 weekdays before
              it, every member conversation active since then, and
              recovers thread replies up to 60 days back): conversations
              re-read done/remaining
              unjoined covers public channels the login is not in: history
              done/remaining, not_member (Slack refuses their history to a
              non-member; name, topic, and purpose only), not_found (Slack no
              longer has them; stored history stays), rescan_every, and
              oldest_rescan_at (every unarchived channel's newest messages
              were read at or after it; archived channels are read once;
              change the period with sync enable --unjoined-rescan)
              every done/remaining pair also carries rate_per_hour and
              eta_seconds once one conversation finished since the daemon
              started, until none remains
  messages    messages stored for the workspace; messages_per_minute,
              while syncing, is what sync stored over the last minute
  oldest_ts   oldest Slack timestamp member coverage reaches
  history_days, history_floor_ts
              how far back history is fetched, counted from the first login;
              conversations stopped at the floor count as done in the last
              segment, and their replies carry history_floor_ts (raise with
              sync enable --history-days)
  unjoined_history_days
              history days of unjoined public channels, absent while they
              follow history_days; at 0 they are not read and the unjoined
              history counts stay 0 (sync enable --unjoined-history-days)
  last_error  most recent failure; units retry on their own with backoff
--format prose renders the same reply as text, a paragraph per login.
--pretty is a view for a human, meant for
` + "`watch -n 5 slack-cli sync status --pretty`" + `: a block per login with a
row per tier, an estimate of the time left from the rate since the daemon
started, and messages stored per minute; agents read the JSON.
Needs the daemon running.`,
		Args: cobra.NoArgs,
	}
	read := func(cmd *cobra.Command, _ []string) (wire.SyncStatus, error) {
		c, err := deps.Daemon()
		if err != nil {
			return wire.SyncStatus{}, err
		}
		path := wire.PathSyncStatus
		if login := command.Login(cmd); login != "" {
			path += "?" + url.Values{"login": {login}}.Encode()
		}
		var reply wire.SyncStatus
		if err := c.Do(cmd.Context(), client.Call{Method: http.MethodGet, Path: path}, &reply); err != nil {
			return wire.SyncStatus{}, err
		}
		return reply, nil
	}
	command.FiniteProse(cmd, "sync_status", read, render)
	pretty := cmd.Flags().Bool("pretty", false, "a block per login for a human, e.g. watch -n 5 slack-cli sync status --pretty")
	document := cmd.RunE
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if !*pretty {
			return document(cmd, args)
		}
		if f := cmd.Flags().Lookup(output.FormatFlag); f != nil && f.Value.String() == string(output.FormatProse) {
			return command.Report(cmd, failure.New(failure.Usage, "--pretty and --format prose are two text views; pick one",
				"rerun with only one of --pretty and --format prose"))
		}
		s, err := read(cmd, args)
		if err != nil {
			return command.Report(cmd, err)
		}
		var buf bytes.Buffer
		if err := renderPretty(&buf, s, time.Now()); err != nil {
			return command.Report(cmd, err)
		}
		if _, err := buf.WriteTo(cmd.OutOrStdout()); err != nil {
			return command.Report(cmd, err)
		}
		return nil
	}
	return cmd
}
