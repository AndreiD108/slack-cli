package harness

import (
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/auth"
)

// TeamID is SmokeWorkspace's immutable Slack team id. The harness acts
// only on a login whose team matches it.
const TeamID = "T0SMOKE0000"

// Workspace is SmokeWorkspace's host. The harness refuses any other
// workspace before sending anything to Slack.
const Workspace = "smokeworkspace.slack.com"

// SmokeHistoryDays is the --history-days the harness logs in with: the
// maximum, so the lanes see the workspace's whole history.
const SmokeHistoryDays = "9999"

// CheckWorkspace normalizes arg like `auth login` and fails unless it is
// the pinned workspace.
func CheckWorkspace(arg string) (string, error) {
	host, err := auth.NormalizeWorkspace(arg)
	if err != nil || host != Workspace {
		return "", fmt.Errorf("refusing to log in: %s=%q is not SmokeWorkspace (%s)", EnvWorkspace, arg, Workspace)
	}
	return host, nil
}

// CheckTeam fails unless observed is the pinned team.
func CheckTeam(observed string) error {
	if observed == "" || observed != TeamID {
		return fmt.Errorf("refusing to act: the smoke login's team is %q, the harness is pinned to SmokeWorkspace (%q)", observed, TeamID)
	}
	return nil
}
