package bus

// Groups are the event families a watcher selects.
const (
	GroupMessages     = "messages"     // top-level messages: new, edited, deleted
	GroupReplies      = "replies"      // thread replies and parent reply-state changes
	GroupReactions    = "reactions"    // reactions added or removed
	GroupMembership   = "membership"   // members joining or leaving a conversation
	GroupConversation = "conversation" // conversations created, renamed, archived, opened
	GroupUsers        = "users"        // member profiles changed, members joined the workspace
)

// Groups lists every group in a stable order.
func Groups() []string {
	return []string{GroupMessages, GroupReplies, GroupReactions, GroupMembership, GroupConversation, GroupUsers}
}

// Lifecycle kinds report the login's feed, not a change; Filter.Match passes
// them for the filter's login and Queue turns them into gaps.
const (
	KindFeedDown    = "feed_down"    // a live feed lost its connection
	KindFeedStopped = "feed_stopped" // the feed's service ended: disabled, expired, removed, or replaced
)

var groups = map[string]string{
	"message":               GroupMessages,
	"message_changed":       GroupMessages,
	"message_deleted":       GroupMessages,
	"message_replied":       GroupReplies,
	"reaction_added":        GroupReactions,
	"reaction_removed":      GroupReactions,
	"member_joined_channel": GroupMembership,
	"member_left_channel":   GroupMembership,
	"channel_joined":        GroupMembership,
	"group_joined":          GroupMembership,
	"mpim_joined":           GroupMembership,
	"channel_left":          GroupMembership,
	"group_left":            GroupMembership,
	"channel_created":       GroupConversation,
	"channel_rename":        GroupConversation,
	"group_rename":          GroupConversation,
	"channel_archive":       GroupConversation,
	"group_archive":         GroupConversation,
	"channel_unarchive":     GroupConversation,
	"group_unarchive":       GroupConversation,
	"im_created":            GroupConversation,
	"im_open":               GroupConversation,
	"mpim_open":             GroupConversation,
	"group_open":            GroupConversation,
	"user_change":           GroupUsers,
	"team_join":             GroupUsers,
}

// Group is the group e belongs to; "" for a kind no group holds. A message
// change inside a thread is a reply.
func Group(e Event) string {
	g := groups[e.Kind]
	if g == GroupMessages && e.Thread != "" {
		return GroupReplies
	}
	return g
}

// Thread names one thread: its conversation and parent ts.
type Thread struct {
	Conversation string
	TS           string
}

// Filter selects one login identity's events: a login name re-registered
// to another team or user is another identity, whose feed may start before
// the old one stops. Conversations and Threads together are the scope: an
// event matches when either holds it, and every event of the login when
// both are empty. Groups empty means every group.
type Filter struct {
	Login, TeamID, UserID string
	Conversations         map[string]bool
	Threads               map[Thread]bool
	Groups                map[string]bool
}

// Match reports whether f selects e. Lifecycle events of the login always
// match.
func (f Filter) Match(e Event) bool {
	if e.Login != f.Login || e.TeamID != f.TeamID || e.UserID != f.UserID {
		return false
	}
	if e.Kind == KindFeedDown || e.Kind == KindFeedStopped {
		return true
	}
	g := Group(e)
	if g == "" || (len(f.Groups) > 0 && !f.Groups[g]) {
		return false
	}
	if len(f.Conversations) == 0 && len(f.Threads) == 0 {
		return true
	}
	if e.Conversation == "" {
		return false
	}
	if f.Conversations[e.Conversation] {
		return true
	}
	// A thread holds its replies (Thread) and its parent (TS).
	return (e.Thread != "" && f.Threads[Thread{e.Conversation, e.Thread}]) ||
		(e.TS != "" && f.Threads[Thread{e.Conversation, e.TS}])
}
