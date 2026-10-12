package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/auth"
)

// The smoke workspace's host and team id live only in the smoke env file;
// the repository pins their SHA-256 digests.
var (
	workspacePin = "c6dbe4613707236c6e98185e76f54cd1ff4d641faba5d7a4bec420ea551628a5"
	teamPin      = "eaf6094f1fa9df1d4f14038d558803c1b8da5e8166fab5da4fe9f4204808fcef"
)

// Workspace is the smoke workspace's host, set by Setup once it matches
// the pin. The harness refuses any other workspace before sending anything
// to Slack.
var Workspace string

// TeamID is the smoke workspace's team id, set by Setup once the login's
// team matches the pin. The harness acts only on a login of that team.
var TeamID string

// SmokeHistoryDays is the --history-days the harness logs in with: the
// maximum, so the lanes see the workspace's whole history.
const SmokeHistoryDays = "9999"

// CheckWorkspace normalizes arg like `auth login` and fails unless it is
// the pinned workspace.
func CheckWorkspace(arg string) (string, error) {
	host, err := auth.NormalizeWorkspace(arg)
	if err != nil || digest(host) != workspacePin {
		return "", fmt.Errorf("refusing to log in: %s=%q is not the pinned smoke workspace", EnvWorkspace, arg)
	}
	return host, nil
}

// CheckTeam fails unless observed is the pinned team.
func CheckTeam(observed string) error {
	if observed == "" || digest(observed) != teamPin {
		return fmt.Errorf("refusing to act: the smoke login's team %q is not the pinned smoke team", observed)
	}
	return nil
}

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}
