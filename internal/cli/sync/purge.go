package sync

import (
	"fmt"
	"net/http"
	"time"

	"github.com/spf13/cobra"

	authreg "github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/cli/command"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/client"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

const purgeFlag = "purge"

// purgeTimeout outlasts the daemon's wait before it answers "running".
const purgeTimeout = 40 * time.Second

// consentFailureDelay slows guessing of a login's consent code.
var consentFailureDelay = time.Second

const purgeHelp = `

--purge, after the settings are saved, deletes every stored message older
than its conversation's history floor: DMs, group DMs, and joined channels
by --history-days, unjoined public channels by --unjoined-history-days (0
deletes every message of every unjoined channel). A thread stays whole,
older replies included, while any of its replies is at or after the floor.
Reactions, files, search entries, and change-journal rows go with each
message; a pending inbox batch that loses a member is cleared and built
again on the next read. Then the archive is compacted. Slack is not
touched. While it runs, every other daemon command fails with class daemon
and next step "retry in 30 seconds"; sync status shows state purging.
The reply's purge has messages_deleted, threads_kept, bytes_reclaimed, and
state done, or state running with a next_step when it outlives the request.
--purge needs the login's --consent-code; ask the human, there is no preview.`

// purgeArgs checks the consent flags of `sync enable`: a code only with
// --purge, and --purge only with a code that matches the login. It runs
// before the settings are saved, so a refused purge changes nothing.
func purgeArgs(cmd *cobra.Command, deps Deps) (bool, error) {
	purge, _ := cmd.Flags().GetBool(purgeFlag)
	code := command.ConsentCode(cmd)
	switch {
	case !purge && code != "":
		return false, failure.New(failure.Usage, "--consent-code applies only with --purge",
			"rerun without --consent-code, or add --purge to delete history below the floors")
	case !purge:
		return false, nil
	case code == "":
		return false, failure.New(failure.Consent, "sync enable --purge deletes stored history and needs the login's --consent-code",
			"ask the human for the login's consent code, then rerun with --consent-code")
	}
	reg, err := deps.Registry()
	if err != nil {
		return false, err
	}
	r, err := reg.Load(cmd.Context())
	if err != nil {
		return false, err
	}
	l, err := r.Resolve(command.Login(cmd))
	if err != nil {
		return false, err
	}
	if err := authreg.VerifyConsent(l, code); err != nil {
		if failure.From(err).Class == failure.Consent {
			time.Sleep(consentFailureDelay)
		}
		return false, err
	}
	return true, nil
}

// purge asks the daemon, which loaded the saved settings, to purge the login.
func purge(cmd *cobra.Command, deps Deps, reload command.DaemonReload) (*wire.SyncPurge, error) {
	if !reload.Reloaded {
		return nil, failure.New(failure.Daemon,
			"the settings are saved, but the daemon did not load them, so nothing was purged",
			fmt.Sprintf("%s, then rerun the same sync enable --purge", reload.NextStep))
	}
	c, err := deps.Daemon()
	if err != nil {
		return nil, err
	}
	var reply wire.SyncPurge
	if err := c.Do(cmd.Context(), client.Call{
		Method: http.MethodPost, Path: wire.PathSyncPurge, ConsentCode: command.ConsentCode(cmd),
		Login: command.Login(cmd), Timeout: purgeTimeout,
	}, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}
