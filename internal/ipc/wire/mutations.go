package wire

import (
	"encoding/json"
	"time"
)

// Mutation paths. Each is a POST behind consent whose body carries the
// CLI's attempt id.
const (
	PathMessageSend       = "/v1/messages/send"       // MessageSendRequest
	PathMessageReply      = "/v1/messages/reply"      // MessageSendRequest with ThreadTS
	PathMessageEdit       = "/v1/messages/edit"       // MessageEditRequest
	PathMessageDelete     = "/v1/messages/delete"     // MessageTarget
	PathReactionAdd       = "/v1/reactions/add"       // ReactionRequest
	PathReactionRemove    = "/v1/reactions/remove"    // ReactionRequest
	PathConversationOpen  = "/v1/conversations/open"  // ConversationOpenRequest
	PathConversationJoin  = "/v1/conversations/join"  // ConversationTarget
	PathConversationLeave = "/v1/conversations/leave" // ConversationTarget
	PathAttemptGet        = "/v1/attempts/get"        // ?id=
)

// Operation names, stored on each attempt.
const (
	OpMessageSend       = "messages.send"
	OpMessageReply      = "messages.reply"
	OpMessageEdit       = "messages.edit"
	OpMessageDelete     = "messages.delete"
	OpReactionAdd       = "reactions.add"
	OpReactionRemove    = "reactions.remove"
	OpConversationOpen  = "conversations.open"
	OpConversationJoin  = "conversations.join"
	OpConversationLeave = "conversations.leave"
)

// FieldLocalPending is set true on a write reply when Slack applied the
// change but the local archive did not take it; reads show it once the live
// feed or reconciliation brings it.
const FieldLocalPending = "local_pending"

// DetailAttemptID and DetailAttemptState are error details every mutation
// failure carries.
const (
	DetailAttemptID    = "attempt_id"
	DetailAttemptState = "attempt_state"
)

// MessageSendRequest posts a message, or a thread reply when ThreadTS is
// set. Conversation is an id, name, #name, or @member DM.
type MessageSendRequest struct {
	AttemptID    string          `json:"attempt_id"`
	Conversation string          `json:"conversation"`
	ThreadTS     string          `json:"thread_ts,omitempty"`
	Broadcast    bool            `json:"broadcast,omitempty"`
	Text         string          `json:"text,omitempty"`
	Blocks       json.RawMessage `json:"blocks,omitempty"`
	// Files are absolute paths to upload and share in the message, which
	// Text then captions; FileTitles[i] titles Files[i].
	Files      []string `json:"files,omitempty"`
	FileTitles []string `json:"file_titles,omitempty"`
}

// MessageEditRequest replaces a message's content.
type MessageEditRequest struct {
	AttemptID    string          `json:"attempt_id"`
	Conversation string          `json:"conversation"`
	TS           string          `json:"ts"`
	Text         string          `json:"text,omitempty"`
	Blocks       json.RawMessage `json:"blocks,omitempty"`
}

// MessageTarget names one message.
type MessageTarget struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
}

// ReactionRequest names one emoji on one message, without colons.
type ReactionRequest struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
	Name         string `json:"name"`
}

// ConversationOpenRequest opens a DM with one member or a group DM with
// several; members are ids, handles, names, or emails.
type ConversationOpenRequest struct {
	AttemptID string   `json:"attempt_id"`
	Members   []string `json:"members"`
}

// ConversationTarget names one conversation.
type ConversationTarget struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
}

// MessageWritten is the reply to send, reply, and edit: the message as
// Slack stored it.
type MessageWritten struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
	ThreadTS     string `json:"thread_ts,omitempty"`
	Broadcast    bool   `json:"broadcast,omitempty"`
	EditedTS     string `json:"edited_ts,omitempty"`
	// Files are the ids of files the message shares, in upload order.
	Files []string `json:"files,omitempty"`
}

// MessageDeleted is the reply to delete.
type MessageDeleted struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
}

// ReactionWritten is the reply to reactions add and remove. Name is the
// name Slack stored, which may be the canonical name of an alias given.
// Unchanged: the member's reaction was already in that state.
type ReactionWritten struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	TS           string `json:"ts"`
	Name         string `json:"name"`
	Unchanged    bool   `json:"unchanged,omitempty"`
}

// ConversationOpened is the reply to open: ConversationKind dm or group_dm.
type ConversationOpened struct {
	AttemptID        string   `json:"attempt_id"`
	Conversation     string   `json:"conversation"`
	ConversationKind string   `json:"conversation_kind"`
	Members          []string `json:"members"`
}

// MembershipChanged is the reply to join and leave. Unchanged: the login
// was already a member (join) or not one (leave).
type MembershipChanged struct {
	AttemptID    string `json:"attempt_id"`
	Conversation string `json:"conversation"`
	Member       bool   `json:"member"`
	Unchanged    bool   `json:"unchanged,omitempty"`
}

// Attempt is one stored mutation attempt.
type Attempt struct {
	ID        string          `json:"id"`
	Login     string          `json:"login"`
	Operation string          `json:"operation"`
	Target    json.RawMessage `json:"target"`
	Snapshot  json.RawMessage `json:"snapshot,omitempty"`
	State     string          `json:"state"`
	// Slack summarizes Slack's reply to the write: {ok, ts?, channel?, files?, error?}.
	Slack json.RawMessage `json:"slack,omitempty"`
	// Result is the reply a confirmed attempt returned, or the error a failed
	// or uncertain one returned.
	Result    json.RawMessage `json:"result,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
	Uploads   []AttemptUpload `json:"uploads,omitempty"`
}

// AttemptUpload reports the last confirmed stage of a private file upload.
type AttemptUpload struct {
	ID    string `json:"id"`
	Title string `json:"title,omitempty"`
	Stage string `json:"stage"` // allocated, uploaded, completed; later steps may be uncertain
}

// AttemptReply is the reply to attempts get.
type AttemptReply struct {
	Attempt Attempt `json:"attempt"`
}
