package wire

import "time"

// Daemon lifecycle endpoints.
const (
	PathHealth = "/v1/health"
	PathReload = "/v1/reload"
)

// Health is the GET /v1/health reply.
type Health struct {
	Version       string       `json:"version"`
	Protocol      int          `json:"protocol"`
	StartedAt     time.Time    `json:"started_at"`
	UptimeSeconds int64        `json:"uptime_seconds"`
	Vector        VectorHealth `json:"vector"`
	// Purging: an archive purge runs; other routes refuse until it ends.
	Purging bool `json:"purging,omitempty"`
}

// Reload is the POST /v1/reload reply: the login registry revision now loaded.
type Reload struct {
	Revision uint64 `json:"revision"`
}

// HeaderLogin names the login a request acts for; absent means the active login.
const HeaderLogin = "X-Slack-CLI-Login"

// DetailDaemonVersion is the error detail naming the daemon's build version
// on a protocol mismatch reply.
const DetailDaemonVersion = "daemon_version"
