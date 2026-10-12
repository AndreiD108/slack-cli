package wire

// Freshness scopes: what part of the archive a block describes.
const (
	ScopeConversation  = "conversation"  // one conversation's history
	ScopeThread        = "thread"        // one thread's replies
	ScopeConversations = "conversations" // the conversation directory
	ScopeMembers       = "members"       // the member directory
	ScopeSaved         = "saved"         // the login's Later list, reminders included
	ScopeReadMarkers   = "read_markers"  // the login's read markers
	ScopeSections      = "sections"      // the login's sidebar sections
	ScopeDrafts        = "drafts"        // ordinary and scheduled unpublished drafts
	ScopeLogin         = "login"         // the whole archive of a login whose sync is off
)

// Freshness states.
const (
	FreshHydrating = "hydrating" // still being fetched; what is missing may not be stored yet
	FreshStale     = "stale"     // sync is off for the login; Reason says why
)

// Reasons of a stale login block.
const (
	ReasonSyncDisabled = "sync_disabled"
	ReasonLoginExpired = "login_expired"
)

// Freshness is present only when it changes what a reply means: a scope
// still hydrating, or one login block when sync is off. A reply without
// blocks has nothing to add about the stored state.
type Freshness struct {
	Scope        string `json:"scope"`
	Conversation string `json:"conversation,omitempty"`
	// Count: a block without conversation and with count summarizes count
	// searched conversations with no result; each field holds for all of them.
	Count    int    `json:"count,omitempty"`
	ThreadTS string `json:"thread_ts,omitempty"`
	State    string `json:"state"`
	Reason   string `json:"reason,omitempty"`
	// OldestTS is how far back a hydrating history is stored so far.
	OldestTS string `json:"oldest_ts,omitempty"`
	// NewestTS is the newest message stored for a login whose sync is off.
	NewestTS string `json:"newest_ts,omitempty"`
	// RepliesPending: the thread has replies the archive has not fetched yet.
	RepliesPending bool `json:"replies_pending,omitempty"`
}
