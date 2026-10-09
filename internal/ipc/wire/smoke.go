package wire

import "encoding/json"

// Smoke routes exist only on a daemon running under a smoke root.
const (
	PathSmokeBootstrap = "/v1/smoke/bootstrap"
	PathSmokeCall      = "/v1/smoke/call"
)

// SmokeBootstrap is the GET /v1/smoke/bootstrap reply: Slack's raw replies
// for the request's login, every page in order.
type SmokeBootstrap struct {
	AuthTest      json.RawMessage   `json:"auth_test"`
	Conversations []json.RawMessage `json:"conversations"`
	Users         []json.RawMessage `json:"users"`
}

// SmokeCall is the POST /v1/smoke/call body: one Slack method the smoke
// harness needs for a fixture, sent through the login's client. The reply
// is Slack's raw JSON.
type SmokeCall struct {
	Method string            `json:"method"`
	Params map[string]string `json:"params"`
}
