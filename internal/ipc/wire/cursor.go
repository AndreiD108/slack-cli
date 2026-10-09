package wire

import (
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/failure"
)

// Cursor directions.
const (
	CursorOlder = "older" // next page holds older messages
	CursorNewer = "newer" // next page holds later replies
	CursorNext  = "next"  // next page continues a name-sorted list
)

// Cursor is the boundary of a page: base64url JSON, opaque to the agent. A
// cursor works only with the command and scope that issued it.
type Cursor struct {
	Command string `json:"c"`           // e.g. "messages history"
	Scope   string `json:"s,omitempty"` // conversation id, or "conversation/thread_ts"
	After   string `json:"k"`           // last item returned: a Slack ts, or a sort key
	ID      string `json:"i,omitempty"` // tie-break id for name-sorted lists
	Dir     string `json:"d"`
}

// Encode returns the cursor string.
func (c Cursor) Encode() string {
	b, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(b)
}

// DecodeCursor parses s and checks it belongs to command and scope; any
// other cursor is a usage failure.
func DecodeCursor(s, command, scope string) (Cursor, error) {
	var c Cursor
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil || (c.After == "" && c.ID == "") {
		return Cursor{}, failure.New(failure.Usage, "--cursor is not a cursor slack-cli issued",
			"pass next_cursor from the previous page unchanged, or rerun without --cursor for the first page")
	}
	if c.Command != command || c.Scope != scope {
		return Cursor{}, failure.New(failure.Usage,
			fmt.Sprintf("--cursor came from another command or scope (%s %s)", c.Command, c.Scope),
			fmt.Sprintf("pass a next_cursor from `slack-cli %s` with the same arguments, or rerun without --cursor", command))
	}
	return c, nil
}
