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
	InboxReadPath        = "/v1/inbox/read"
	InboxAckPath         = "/v1/inbox/ack"
)

// InboxRequest selects local history and event types; nil event types preserves selection on update.
type InboxRequest struct {
	Name       string   `json:"name"`
	Since      string   `json:"since,omitempty"`
	Cursor     string   `json:"cursor,omitempty"`
	EventTypes []string `json:"event_types,omitempty"`
	Limit      int      `json:"limit,omitempty"`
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
	Name               string        `json:"name"`
	Generation         string        `json:"generation"`
	EventTypes         []string      `json:"event_types"`
	Cursor             string        `json:"cursor"`
	Start              InboxStart    `json:"start"`
	RecordingStartedAt time.Time     `json:"recording_started_at"`
	CreatedAt          time.Time     `json:"created_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
	LastCollectedAt    *time.Time    `json:"last_collected_at"`
	LastAcknowledgedAt *time.Time    `json:"last_acknowledged_at"`
	PendingCount       int64         `json:"pending_count"`
	DeliveryMode       string        `json:"delivery_mode"`
	DeliveryState      string        `json:"delivery_state"`
	Webhook            *InboxWebhook `json:"webhook,omitempty"`
}

// InboxReply returns one subscription.
type InboxReply struct {
	Inbox Inbox `json:"inbox"`
}

// InboxesReply returns all subscriptions for the selected identity.
type InboxesReply struct {
	Items []Inbox `json:"items"`
}

// InboxBatch returns frozen event membership with current local content.
type InboxBatch struct {
	Name      string       `json:"name"`
	BatchID   string       `json:"batch_id,omitempty"`
	AckCursor string       `json:"ack_cursor,omitempty"`
	Items     []InboxEvent `json:"items"`
	Freshness []Freshness  `json:"freshness,omitempty"`
}

// InboxEvent is a retained observation, not a historical message body.
type InboxEvent struct {
	EventID      string    `json:"event_id"`
	EventType    string    `json:"event_type"`
	RecordedAt   time.Time `json:"recorded_at"`
	Conversation string    `json:"conversation"`
	TS           string    `json:"ts"`
	ThreadTS     string    `json:"thread_ts,omitempty"`
	AuthorID     string    `json:"author_id,omitempty"`
	Reaction     string    `json:"reaction,omitempty"`
	ActorID      string    `json:"actor_id,omitempty"`
	Message      *Message  `json:"message,omitempty"`
}

// InboxAcknowledged confirms progress without deleting retained events.
type InboxAcknowledged struct {
	Name         string `json:"name"`
	Acknowledged bool   `json:"acknowledged"`
	Cursor       string `json:"cursor"`
}

// InboxDeleted confirms only subscription removal.
type InboxDeleted struct {
	Name    string `json:"name"`
	Deleted bool   `json:"deleted"`
}
