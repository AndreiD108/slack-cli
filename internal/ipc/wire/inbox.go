package wire

import "time"

// Inbox management routes operate only on the local archive.
const (
	InboxListPath        = "/v1/inbox/list"
	InboxGetPath         = "/v1/inbox/get"
	InboxCreatePath      = "/v1/inbox/create"
	InboxUpdatePath      = "/v1/inbox/update"
	InboxResetPath       = "/v1/inbox/reset"
	InboxDeletePath      = "/v1/inbox/delete"
	InboxPositionCommand = "inbox position"
)

// InboxRequest selects local history and event types; nil event types preserves selection on update.
type InboxRequest struct {
	Name       string   `json:"name"`
	Since      string   `json:"since,omitempty"`
	Cursor     string   `json:"cursor,omitempty"`
	EventTypes []string `json:"event_types,omitempty"`
}

// InboxStart makes history clamping visible without claiming earlier observations.
type InboxStart struct {
	Mode            string     `json:"mode"`
	RequestedAt     *time.Time `json:"requested_at,omitempty"`
	RequestedCursor string     `json:"requested_cursor,omitempty"`
	EffectiveAt     *time.Time `json:"effective_at,omitempty"`
	Cursor          string     `json:"cursor"`
	Adjustment      string     `json:"adjustment,omitempty"`
}

// Inbox is subscription state, not a collection of message copies.
type Inbox struct {
	Name               string     `json:"name"`
	Generation         string     `json:"generation"`
	EventTypes         []string   `json:"event_types"`
	Cursor             string     `json:"cursor"`
	Start              InboxStart `json:"start"`
	RecordingStartedAt time.Time  `json:"recording_started_at"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
	LastCollectedAt    *time.Time `json:"last_collected_at"`
	LastAcknowledgedAt *time.Time `json:"last_acknowledged_at"`
	PendingCount       int64      `json:"pending_count"`
	DeliveryMode       string     `json:"delivery_mode"`
	DeliveryState      string     `json:"delivery_state"`
}

// InboxReply returns one subscription.
type InboxReply struct {
	Inbox Inbox `json:"inbox"`
}

// InboxesReply returns all subscriptions for the selected identity.
type InboxesReply struct {
	Items []Inbox `json:"items"`
}

// InboxDeleted confirms only subscription removal.
type InboxDeleted struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}
