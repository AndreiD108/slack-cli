package auth

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func writeReadiness(ctx context.Context, w io.Writer, deps Deps, l authreg.Summary, reload command.DaemonReload) {
	state := "disabled"
	if l.SyncEnabled {
		state = "enabled"
	}
	_, _ = fmt.Fprintf(w, "Sync is %s. History depth: %d days before the first login (starting %s).\n", state, l.HistoryDays, l.HistoryFloorAt.Format("2006-01-02"))
	var status *wire.SyncLogin
	if reload.Reloaded {
		c, err := deps.Daemon()
		if err == nil {
			var reply wire.SyncStatus
			err = c.Do(ctx, client.Call{Method: http.MethodGet, Path: wire.PathSyncStatus + "?" + url.Values{"login": {l.Name}}.Encode(), Timeout: 2 * time.Second}, &reply)
			if err == nil {
				for i := range reply.Logins {
					if reply.Logins[i].Login == l.Name {
						status = &reply.Logins[i]
						break
					}
				}
			}
		}
	}
	_, _ = fmt.Fprintln(w, archiveReadiness(status))
	_, _ = fmt.Fprintln(w, "Progress: slack-cli sync status --pretty")
}

func archiveCondition(s *wire.SyncLogin) string {
	if s == nil {
		return "unknown"
	}
	switch s.State {
	case wire.SyncDisabled, wire.SyncExpired, wire.SyncBlocked, wire.SyncStarting, wire.SyncSyncing:
		return s.State
	case wire.SyncIdle:
		if s.Feed.State == wire.FeedLive && s.Feed.Reconciling == 0 && s.LastError == nil {
			return "caught_up"
		}
		return "waiting"
	default:
		return "unknown"
	}
}

func archiveReadiness(s *wire.SyncLogin) string {
	switch archiveCondition(s) {
	case wire.SyncDisabled:
		return "The archive is not updating because sync is disabled. Enable it with slack-cli sync enable."
	case wire.SyncExpired:
		return "The daemon reports an expired session; the archive is not updating. Run slack-cli auth login again."
	case wire.SyncBlocked:
		return "Archive synchronization is blocked. Check sync status for the required action."
	case wire.SyncStarting:
		return "The archive is starting to populate; reads return only content already stored."
	case wire.SyncSyncing:
		return "The archive is still populating or catching up; reads return only content already stored."
	case "caught_up":
		return "The archive is caught up within configured coverage; history and Slack access limits still apply."
	case "waiting":
		return "The archive is still connecting to Slack or checking for missed changes; recent changes may be missing."
	default:
		return "Archive readiness is unknown; successful login does not mean the archive is ready."
	}
}
