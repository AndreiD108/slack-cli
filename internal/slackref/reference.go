// Package slackref decodes Slack links without opening them.
package slackref

import (
	"net/url"
	"regexp"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// Identity fences a link to the selected login, without selecting a login.
type Identity struct {
	Workspace string
	TeamID    string
}

// Validate checks the link against the daemon's selected login.
func (i Identity) Validate(team, workspace string) error {
	if (i.TeamID != "" && i.TeamID != team) || (i.Workspace != "" && !strings.EqualFold(i.Workspace, workspace)) {
		return failure.New(failure.Usage, "Slack URL does not belong to the selected login",
			"run `slack-cli auth list`, then pass --login <name> for the URL's workspace; no login was changed")
	}
	return nil
}

// Reference keeps the linked message separate from its thread parent.
type Reference struct {
	Identity
	Conversation string
	TS           string
	ThreadTS     string
}

var (
	conversationID = regexp.MustCompile(`^[CDG][A-Z0-9]+$`)
	teamID         = regexp.MustCompile(`^T[A-Z0-9]+$`)
	workspaceHost  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*\.slack\.com$`)
	dottedTS       = regexp.MustCompile(`^[0-9]+\.[0-9]+$`)
	packedTS       = regexp.MustCompile(`^p[0-9]{16}$`)
)

// IsURL distinguishes URL inputs from the existing ID form.
func IsURL(s string) bool {
	return strings.ContainsAny(s, "/:")
}

// Parse accepts workspace archive links and app-client channel/message/thread links.
// Errors never include the private URL.
func Parse(raw string) (Reference, error) {
	var r Reference
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" || u.Fragment != "" {
		return r, invalid()
	}
	host := strings.ToLower(u.Host)
	p := strings.Split(strings.TrimSuffix(u.Path, "/"), "/")
	switch {
	case host == "app.slack.com":
		if len(p) < 4 || p[1] != "client" || !teamID.MatchString(p[2]) {
			return r, invalid()
		}
		r.TeamID, r.Conversation = p[2], p[3]
		switch {
		case len(p) == 4:
		case len(p) == 5:
			r.TS, err = timestamp(p[4])
		case len(p) == 6 && p[4] == "thread":
			c, ts, ok := strings.Cut(p[5], "-")
			if !ok || c != r.Conversation {
				return r, invalid()
			}
			r.ThreadTS, err = timestamp(ts)
		default:
			return r, invalid()
		}
	case workspaceHost.MatchString(host):
		if (len(p) != 3 && len(p) != 4) || p[1] != "archives" {
			return r, invalid()
		}
		r.Workspace, r.Conversation = host, p[2]
		if len(p) == 4 {
			if !packedTS.MatchString(p[3]) {
				return r, invalid()
			}
			r.TS, err = timestamp(p[3])
		}
	default:
		return r, invalid()
	}
	if err != nil || !conversationID.MatchString(r.Conversation) {
		return r, invalid()
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil {
		return r, invalid()
	}
	for _, key := range []string{"cid", "channel"} {
		for _, c := range q[key] {
			if c != r.Conversation {
				return r, invalid()
			}
		}
	}
	for _, key := range []string{"message_ts", "thread_ts"} {
		target := &r.TS
		if key == "thread_ts" {
			target = &r.ThreadTS
		}
		for _, value := range q[key] {
			ts, err := timestamp(value)
			if err != nil || (*target != "" && *target != ts) {
				return r, invalid()
			}
			*target = ts
		}
	}
	return r, nil
}

func timestamp(s string) (string, error) {
	if packedTS.MatchString(s) {
		return s[1:11] + "." + s[11:], nil
	}
	if dottedTS.MatchString(s) {
		return s, nil
	}
	return "", invalid()
}

func invalid() error {
	return failure.New(failure.Usage, "invalid or conflicting Slack URL reference",
		"pass an HTTPS Slack archive or app-client link with matching conversation references, or use the conversation ID and timestamp form")
}
