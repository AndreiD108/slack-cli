package wire

import "encoding/json"

// Smoke routes exist only on a daemon running under a smoke root.
const (
	PathSmokeBootstrap  = "/v1/smoke/bootstrap"
	PathSmokeCall       = "/v1/smoke/call"
	PathSmokeFeedDrop   = "/v1/smoke/feed/drop"
	PathSmokeFeedFrames = "/v1/smoke/feed/frames"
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

// SmokeFeedDrop is the POST /v1/smoke/feed/drop reply. Dropped is false when
// the login's feed was not live; nothing changed then.
type SmokeFeedDrop struct {
	Dropped bool `json:"dropped"`
}

// SmokeFeedFrames is the GET /v1/smoke/feed/frames reply: the newest raw
// websocket frames of the login's feed, oldest first.
type SmokeFeedFrames struct {
	Frames []json.RawMessage `json:"frames"`
}
