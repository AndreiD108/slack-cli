package wire

import "encoding/json"

// PathSmokeBootstrap exists only on a daemon running under a smoke root.
const PathSmokeBootstrap = "/v1/smoke/bootstrap"

// SmokeBootstrap is the GET /v1/smoke/bootstrap reply: Slack's raw replies
// for the request's login, every page in order.
type SmokeBootstrap struct {
	AuthTest      json.RawMessage   `json:"auth_test"`
	Conversations []json.RawMessage `json:"conversations"`
	Users         []json.RawMessage `json:"users"`
}
