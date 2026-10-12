package wire

import (
	"net/url"
	"regexp"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// PathMessagesList serves exact archive enumeration.
const PathMessagesList = "/v1/messages/list"

// CommandMessagesList fences enumeration cursors from other commands.
const CommandMessagesList = "messages list"

// MessagesQuery selects messages across all stored conversations.
type MessagesQuery struct {
	Users, Types []string
	Joined       *bool
	Since, Until string
	Contains     string
	Limit        int
	Cursor       string
	Full         bool
}

// Values encodes q as query parameters.
func (q MessagesQuery) Values() url.Values {
	v := url.Values{"user": q.Users, "type": q.Types}
	setBool(v, "joined", q.Joined)
	setNonEmpty(v, "since", q.Since)
	setNonEmpty(v, "until", q.Until)
	setNonEmpty(v, "contains", q.Contains)
	setNonEmpty(v, "cursor", q.Cursor)
	setLimit(v, q.Limit)
	setFull(v, q.Full)
	return v
}

var enumerationTS = regexp.MustCompile(`^[0-9]{10}\.[0-9]{6}$`)

// ParseMessagesQuery decodes Values and validates filters and page size.
func ParseMessagesQuery(v url.Values) (MessagesQuery, error) {
	q := MessagesQuery{Users: v["user"], Types: v["type"], Since: v.Get("since"), Until: v.Get("until"), Cursor: v.Get("cursor")}
	var err error
	if q.Contains, err = parseContains(v, CommandMessagesList); err != nil {
		return q, err
	}
	if q.Joined, err = parseBool(v, "joined"); err != nil {
		return q, err
	}
	if q.Full, err = parseFull(v); err != nil {
		return q, err
	}
	if q.Limit, err = parseLimit(v, DefaultHistoryLimit); err != nil {
		return q, err
	}
	for _, k := range q.Types {
		if k != KindChannel && k != KindPrivate && k != KindDM && k != KindGroupDM {
			return q, failure.New(failure.Usage, "invalid conversation type: "+k, "pass --type channel, private, dm, or group_dm")
		}
	}
	for _, u := range q.Users {
		if u == "" {
			return q, failure.New(failure.Usage, "empty author filter", "pass --user with a stored author id or exact name")
		}
	}
	for _, ts := range []string{q.Since, q.Until} {
		if ts != "" && !enumerationTS.MatchString(ts) {
			return q, queryError("time", ts)
		}
	}
	if q.Since != "" && q.Until != "" && q.Since > q.Until {
		return q, failure.New(failure.Usage, "--since is after --until", "pass --since at or before --until")
	}
	return q, nil
}
