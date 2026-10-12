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
)

// Freshness states. Only the conversation and thread scopes use gap and
// partial.
const (
	FreshCurrent   = "current"   // matches Slack: reconciled, and the live feed is applying changes
	FreshHydrating = "hydrating" // history is still being fetched; older messages may be missing
	FreshStale     = "stale"     // not refreshed since it may have changed: feed off or down, or never reconciled
	FreshGap       = "gap"       // a known missing range is waiting for reconciliation
	FreshPartial   = "partial"   // frozen; reason says why
)

// Freshness says how far one scope of a read can be trusted. Every read
// reply carries one block per scope it answers from.
type Freshness struct {
	Scope        string `json:"scope"`
	Conversation string `json:"conversation,omitempty"`
	// Count: a block without conversation and with count summarizes count
	// searched conversations with no result; each field holds for all of them.
	Count    int    `json:"count,omitempty"`
	ThreadTS string `json:"thread_ts,omitempty"`
	// State is omitted by search when recovery is the only coverage warning.
	State string `json:"state,omitempty"`
	// Reason explains partial: left_private (a private channel the login
	// left), not_member (Slack refuses an unjoined channel's history),
	// plan_limit (the workspace plan may hide older history).
	Reason string `json:"reason,omitempty"`
	// OldestTS is how far back the stored history reaches; every message
	// between it and NewestTS is stored unless a gap says otherwise.
	OldestTS string `json:"oldest_ts,omitempty"`
	// OlderRemaining is false once Slack returned nothing older than
	// OldestTS; an older message absent locally then does not exist.
	OlderRemaining *bool `json:"older_remaining,omitempty"`
	// HistoryFloorTS is set when the conversation's history cap stopped the
	// history at OldestTS: older messages exist on Slack but are outside the
	// configured history days; a human raises them with sync enable
	// --history-days, or --unjoined-history-days for an unjoined public
	// channel.
	HistoryFloorTS string `json:"history_floor_ts,omitempty"`
	// NewestTS is how far forward stored history is known complete: the
	// newest ts applied from history pages or live events, or the point a
	// reconciliation checked up to, which can be newer than any message.
	NewestTS     string `json:"newest_ts,omitempty"`
	ReconciledAt string `json:"reconciled_at,omitempty"` // RFC 3339; last reconciliation with Slack
	GapPending   bool   `json:"gap_pending,omitempty"`   // a known gap is open
	// PartialByDesign marks an unjoined public channel: no live updates,
	// refreshed by rescans; RescannedAt is the last one.
	PartialByDesign bool   `json:"partial_by_design,omitempty"`
	RescannedAt     string `json:"rescanned_at,omitempty"`
	// RepliesPending: the thread has replies the archive has not fetched yet.
	RepliesPending bool `json:"replies_pending,omitempty"`
	// ListedAt is when the last complete read of a directory or
	// organization resource from Slack started (RFC 3339).
	ListedAt string `json:"listed_at,omitempty"`
}
