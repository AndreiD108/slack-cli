package auth

import (
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// LoginStep is the next step whenever a workspace needs a new browser session.
func LoginStep(workspace string) string {
	if workspace == "" {
		workspace = "<workspace>"
	}
	return fmt.Sprintf("ask the human to run `slack-cli auth login %s`; agents cannot log in", workspace)
}

// ExpiredError is the failure for every command on an expired login; code
// is Slack's rejection code.
func ExpiredError(name, workspace, code string) *failure.Error {
	reason := "rejected"
	if code != "" {
		reason = "rejected (" + code + ")"
	}
	return failure.New(failure.Auth,
		fmt.Sprintf("login %q has expired: Slack %s its session", name, reason),
		LoginStep(workspace)).
		WithDetails(map[string]any{"login": name, "workspace": workspace})
}

// NoActiveLogin is the failure for a command without --login when no login
// is active; haveLogins tells whether any login exists.
func NoActiveLogin(haveLogins bool) *failure.Error {
	if !haveLogins {
		return failure.New(failure.Auth, "no Slack login is configured", LoginStep(""))
	}
	return failure.New(failure.Auth, "no login is active",
		"pass --login <name>, or run `slack-cli auth use <name>`; `slack-cli auth list` shows the names")
}

// UnknownLogin is the failure for a login name the registry lacks.
func UnknownLogin(name string) *failure.Error {
	return failure.New(failure.NotFound, fmt.Sprintf("no login named %q", name),
		"run `slack-cli auth list` for the login names").
		WithDetails(map[string]any{"login": name})
}
