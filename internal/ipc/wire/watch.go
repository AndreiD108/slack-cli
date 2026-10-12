package wire

import (
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/failure"
)

// PathWatch streams one login's events as NDJSON records; WatchQuery.
const PathWatch = "/v1/watch"

// Watch record kinds, in the order a stream can produce them.
const (
	WatchSubscribed   = "subscribed"
	WatchEvent        = "event"
	WatchGap          = "gap"
	WatchLoginExpired = "login_expired" // last record
	WatchClosed       = "closed"        // last record
)

// Gap reasons.
const (
	GapOverflow         = "overflow"          // the reader fell behind; events were dropped
	GapFeedDisconnected = "feed_disconnected" // the live feed went down; events until it reconnects are missed
)

// Closed reasons.
const (
	ClosedDaemonStopped = "daemon_stopped"
	ClosedSyncDisabled  = "sync_disabled"
	ClosedLoginRemoved  = "login_removed"
	ClosedLoginReplaced = "login_replaced" // the login name now holds another team or user
	ClosedLoginBlocked  = "login_blocked"  // the archive holds another user's copy of the team
	ClosedArchivePurge  = "archive_purge"  // an archive purge closed every stream; rerun after it
)

// WatchThread names a thread: conversation and parent ts.
type WatchThread struct {
	Conversation string `json:"conversation"`
	ThreadTS     string `json:"thread_ts"`
}

// WatchQuery is a watch's filter as the CLI sends it: conversations by id or
// name, threads as conversation:thread_ts, and groups from bus.Groups (none
// means all).
type WatchQuery struct {
	Conversations []string
	Threads       []WatchThread
	Kinds         []string
}

// Values encodes q as query parameters.
func (q WatchQuery) Values() url.Values {
	v := url.Values{}
	for _, c := range q.Conversations {
		v.Add("conversation", c)
	}
	for _, t := range q.Threads {
		v.Add("thread", t.Conversation+":"+t.ThreadTS)
	}
	if len(q.Kinds) > 0 {
		v.Set("kinds", strings.Join(q.Kinds, ","))
	}
	return v
}

const watchHelp = "run `slack-cli watch --help`"

// ParseWatchQuery decodes Values; a bad value is a usage failure.
func ParseWatchQuery(v url.Values) (WatchQuery, error) {
	var q WatchQuery
	for _, c := range v["conversation"] {
		if c = strings.TrimSpace(c); c == "" {
			return q, failure.New(failure.Usage, "--conversation is empty", watchHelp)
		}
		q.Conversations = append(q.Conversations, c)
	}
	for _, raw := range v["thread"] {
		t, err := ParseWatchThread(raw)
		if err != nil {
			return q, err
		}
		q.Threads = append(q.Threads, t)
	}
	if s := v.Get("kinds"); s != "" {
		for k := range strings.SplitSeq(s, ",") {
			k = strings.TrimSpace(k)
			if !slices.Contains(bus.Groups(), k) {
				return q, failure.New(failure.Usage, fmt.Sprintf("--kinds names %q, which is not a kind", k),
					"pass a comma-separated subset of "+strings.Join(bus.Groups(), ","))
			}
			if !slices.Contains(q.Kinds, k) {
				q.Kinds = append(q.Kinds, k)
			}
		}
	}
	return q, nil
}

var threadTS = regexp.MustCompile(`^(\d{10})\.(\d{1,6})$`)

// ParseWatchThread reads conversation:thread_ts; the ts is padded to six
// fraction digits, as stored and published.
func ParseWatchThread(raw string) (WatchThread, error) {
	i := strings.LastIndex(raw, ":")
	conv, ts := strings.TrimSpace(raw[:max(i, 0)]), raw[i+1:]
	m := threadTS.FindStringSubmatch(ts)
	if i < 0 || conv == "" || m == nil {
		return WatchThread{}, failure.New(failure.Usage,
			fmt.Sprintf("--thread %q is not <conversation>:<thread_ts>", raw),
			"pass the conversation id or name and the parent's ts, e.g. C0123ABCD:1712345678.123456; "+watchHelp)
	}
	return WatchThread{Conversation: conv, ThreadTS: m[1] + "." + m[2] + strings.Repeat("0", 6-len(m[2]))}, nil
}

// WatchConversation is a resolved --conversation.
type WatchConversation struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// WatchFilter is the filter the daemon applies, conversations resolved.
type WatchFilter struct {
	Conversations []WatchConversation `json:"conversations"`
	Threads       []WatchThread       `json:"threads"`
	Kinds         []string            `json:"kinds"` // every group when the query named none
}

// WatchSubscribedRecord is the first record of every stream.
type WatchSubscribedRecord struct {
	Login     string      `json:"login"`
	Workspace string      `json:"workspace"`
	TeamID    string      `json:"team_id"`
	FeedLive  bool        `json:"feed_live"` // false: events arrive only once the feed connects
	Filter    WatchFilter `json:"filter"`
}

// WatchEventRecord is one applied change, published after the archive
// stored it. Message is the stored message the change is about, as
// messages get returns it after the change; Member is the member a
// membership or users event is about.
type WatchEventRecord struct {
	Type         string   `json:"type"`  // Slack's event type or message subtype
	Group        string   `json:"group"` // the --kinds group it matched
	Conversation string   `json:"conversation,omitempty"`
	ThreadTS     string   `json:"thread_ts,omitempty"` // parent ts when the change is in a thread
	TS           string   `json:"ts,omitempty"`        // the message the change is about
	Message      *Message `json:"message,omitempty"`
	Member       string   `json:"member,omitempty"`
}

// WatchGapRecord says events were missed between the records around it.
type WatchGapRecord struct {
	Reason  string `json:"reason"`            // GapOverflow or GapFeedDisconnected
	Dropped int    `json:"dropped,omitempty"` // events dropped because the reader fell behind
	FromTS  string `json:"from_ts,omitempty"` // ts range of the dropped messages
	ToTS    string `json:"to_ts,omitempty"`
	At      string `json:"at"` // RFC 3339: when the gap began
}

// WatchEndRecord ends a stream: login_expired or closed.
type WatchEndRecord struct {
	Reason   string `json:"reason,omitempty"` // closed: a Closed* reason
	Login    string `json:"login"`
	Message  string `json:"message"`
	NextStep string `json:"next_step"`
}
