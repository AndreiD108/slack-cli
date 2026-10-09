package auth

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// notWorkspaces are slack.com hosts that serve Slack itself, not a workspace.
var notWorkspaces = map[string]bool{"app.slack.com": true, "api.slack.com": true, "www.slack.com": true}

// NormalizeWorkspace turns `acme`, `acme.slack.com`, or a workspace URL into
// the host, e.g. acme.slack.com.
func NormalizeWorkspace(arg string) (string, error) {
	host := strings.ToLower(strings.TrimSpace(arg))
	if strings.Contains(host, "://") {
		u, err := url.Parse(host)
		if err != nil || u.Scheme != "https" || u.Port() != "" || u.User != nil {
			return "", badWorkspace(arg)
		}
		host = u.Hostname()
	}
	host = strings.TrimSuffix(host, "/")
	if !strings.Contains(host, ".") {
		host += ".slack.com"
	}
	if !slackapi.IsWorkspaceHost(host) || notWorkspaces[host] {
		return "", badWorkspace(arg)
	}
	return host, nil
}

// DefaultName is the login name for a workspace host: its first label.
func DefaultName(host string) string {
	name, _, _ := strings.Cut(host, ".")
	return name
}

func badWorkspace(arg string) *failure.Error {
	return failure.New(failure.Usage,
		fmt.Sprintf("%q is not a Slack workspace; give its subdomain, host, or URL, e.g. acme, acme.slack.com, https://acme.slack.com", arg),
		"rerun with the workspace URL from the Slack workspace menu (the name ending in .slack.com)")
}
