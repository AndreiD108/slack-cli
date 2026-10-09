package wire

import "encoding/json"

// Smoke routes exist only on a daemon running under a smoke root.
const (
	PathSmokeCall       = "/v1/smoke/call"
	PathSmokeFeedDrop   = "/v1/smoke/feed/drop"
	PathSmokeFeedFrames = "/v1/smoke/feed/frames"
)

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
