package wire

import "time"

// InboxWebhookPath prefixes local webhook configuration routes.
const InboxWebhookPath = "/v1/inbox/webhook/"

// InboxWebhookRequest authorizes one destination; the bearer is never returned.
type InboxWebhookRequest struct {
	Name           string `json:"name"`
	URL            string `json:"url,omitempty"`
	Bearer         string `json:"bearer,omitempty"`
	BatchSize      int    `json:"batch_size,omitempty"`
	MaxWaitSeconds int    `json:"max_wait_seconds,omitempty"`
}

// InboxWebhook reports configuration and durable delivery diagnostics without secrets.
type InboxWebhook struct {
	URL             string     `json:"url"`
	BatchSize       int        `json:"batch_size"`
	MaxWaitSeconds  int        `json:"max_wait_seconds"`
	Paused          bool       `json:"paused"`
	Authenticated   bool       `json:"authenticated"`
	LastDeliveredAt *time.Time `json:"last_delivered_at"`
	LastFailure     string     `json:"last_failure,omitempty"`
	AttemptCount    int        `json:"attempt_count"`
	NextRetryAt     *time.Time `json:"next_retry_at"`
}

// InboxDelivery is the versioned receiver protocol, not a CLI output document.
type InboxDelivery struct {
	Schema string `json:"schema"`
	Kind   string `json:"kind"`
	InboxBatch
}
