package bus

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestGroup(t *testing.T) {
	for _, tc := range []struct {
		e    Event
		want string
	}{
		{Event{Kind: "message"}, GroupMessages},
		{Event{Kind: "message_changed"}, GroupMessages},
		{Event{Kind: "message", Thread: "1700000000.000100"}, GroupReplies},
		{Event{Kind: "message_deleted", Thread: "1700000000.000100"}, GroupReplies},
		{Event{Kind: "message_replied", Thread: "1700000000.000100"}, GroupReplies},
		{Event{Kind: "reaction_added", Thread: "1700000000.000100"}, GroupReactions},
		{Event{Kind: "member_joined_channel"}, GroupMembership},
		{Event{Kind: "channel_rename"}, GroupConversation},
		{Event{Kind: "user_change"}, GroupUsers},
		{Event{Kind: "pin_added"}, ""},
	} {
		assert.Equal(t, tc.want, Group(tc.e), tc.e.Kind)
	}
}

func TestFilterFencesLoginIdentity(t *testing.T) {
	f := Filter{Login: "a", TeamID: "T1", UserID: "U1", Conversations: map[string]bool{"C1": true}}
	ok := Event{Kind: "message", Login: "a", TeamID: "T1", UserID: "U1", Conversation: "C1"}
	assert.True(t, f.Match(ok))
	// The login name re-registered: the new identity's feed starts before
	// the old one's feed_stopped, and its events never reach the old watch.
	for name, e := range map[string]Event{
		"other team":           {Kind: "message", Login: "a", TeamID: "T2", UserID: "U1", Conversation: "C1"},
		"other user":           {Kind: "message", Login: "a", TeamID: "T1", UserID: "U2", Conversation: "C1"},
		"other team lifecycle": {Kind: KindFeedDown, Login: "a", TeamID: "T2", UserID: "U9"},
	} {
		assert.False(t, f.Match(e), name)
	}
	assert.True(t, f.Match(Event{Kind: KindFeedStopped, Login: "a", TeamID: "T1", UserID: "U1"}))
}

func TestFilterMatch(t *testing.T) {
	const parent, reply = "1700000000.000100", "1700000000.000200"
	msg := func(conv, thread, ts string) Event {
		return Event{Kind: "message", Login: "a", Conversation: conv, Thread: thread, TS: ts}
	}
	all := Filter{Login: "a"}
	conv := Filter{Login: "a", Conversations: map[string]bool{"C1": true}}
	thread := Filter{Login: "a", Threads: map[Thread]bool{{"C2", parent}: true}}
	both := Filter{Login: "a", Conversations: map[string]bool{"C1": true}, Threads: map[Thread]bool{{"C2", parent}: true}}
	replies := Filter{Login: "a", Conversations: map[string]bool{"C1": true}, Groups: map[string]bool{GroupReplies: true}}

	for _, tc := range []struct {
		name string
		f    Filter
		e    Event
		want bool
	}{
		{"workspace-wide", all, msg("C9", "", reply), true},
		{"workspace-wide users event", all, Event{Kind: "user_change", Login: "a"}, true},
		{"other login", all, Event{Kind: "message", Login: "b", Conversation: "C1"}, false},
		{"unknown kind", all, Event{Kind: "pin_added", Login: "a", Conversation: "C1"}, false},
		{"conversation hit", conv, msg("C1", "", reply), true},
		{"conversation reply hit", conv, msg("C1", parent, reply), true},
		{"conversation miss", conv, msg("C2", "", reply), false},
		{"no conversation", conv, Event{Kind: "user_change", Login: "a"}, false},
		{"thread reply", thread, msg("C2", parent, reply), true},
		{"thread parent edit", thread, Event{Kind: "message_changed", Login: "a", Conversation: "C2", TS: parent}, true},
		{"thread parent reaction", thread, Event{Kind: "reaction_added", Login: "a", Conversation: "C2", TS: parent}, true},
		{"thread replied", thread, Event{Kind: "message_replied", Login: "a", Conversation: "C2", Thread: parent, TS: parent}, true},
		{"other thread", thread, msg("C2", "1700000000.000900", reply), false},
		{"same ts other conversation", thread, msg("C3", parent, reply), false},
		{"top-level in thread conversation", thread, msg("C2", "", reply), false},
		{"union conversation", both, msg("C1", "", reply), true},
		{"union thread", both, msg("C2", parent, reply), true},
		{"group selects replies", replies, msg("C1", parent, reply), true},
		{"group drops top-level", replies, msg("C1", "", reply), false},
		{"lifecycle passes filters", replies, Event{Kind: KindFeedDown, Login: "a"}, true},
		{"lifecycle of other login", replies, Event{Kind: KindFeedStopped, Login: "b"}, false},
	} {
		assert.Equal(t, tc.want, tc.f.Match(tc.e), tc.name)
	}
}
