package wire

import "time"

// Daemon lifecycle endpoints.
const (
	PathHealth = "/v1/health"
	PathReload = "/v1/reload"
)

// Health is the GET /v1/health reply.
type Health struct {
	Version       string    `json:"version"`
	Protocol      int       `json:"protocol"`
	StartedAt     time.Time `json:"started_at"`
	UptimeSeconds int64     `json:"uptime_seconds"`
}

// Reload is the POST /v1/reload reply: the registry generation now loaded.
type Reload struct {
	Generation uint64 `json:"generation"`
}

// DetailDaemonVersion is the error detail naming the daemon's build version
// on a protocol mismatch reply.
const DetailDaemonVersion = "daemon_version"
