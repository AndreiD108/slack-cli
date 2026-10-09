package live

import (
	"encoding/json"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/sync/live/slackws"
)

// event turns a frame into the change it applies. A message subtype that
// changes another message is its own kind; every other message subtype is a
// new message.
func event(f slackws.Frame) apply.Event {
	kind := f.Type
	if f.Type == apply.KindMessage {
		switch f.Subtype {
		case apply.KindMessageChanged, apply.KindMessageDeleted, apply.KindMessageReplied:
			kind = f.Subtype
		}
	}
	return apply.Event{Kind: kind, Raw: f.Raw}
}

// where names the conversation and message ts a frame touches, for a gap
// when the frame cannot be applied; either may be "".
func where(raw json.RawMessage) (conversation, ts string) {
	var e struct {
		Channel   json.RawMessage `json:"channel"`
		TS        string          `json:"ts"`
		DeletedTS string          `json:"deleted_ts"`
		Message   struct {
			TS string `json:"ts"`
		} `json:"message"`
		Item struct {
			Channel string `json:"channel"`
			TS      string `json:"ts"`
		} `json:"item"`
	}
	if json.Unmarshal(raw, &e) != nil {
		return "", ""
	}
	conversation = channelID(e.Channel)
	if conversation == "" {
		conversation = e.Item.Channel
	}
	for _, ts := range []string{e.DeletedTS, e.Message.TS, e.Item.TS, e.TS} {
		if ts != "" {
			return conversation, ts
		}
	}
	return conversation, ""
}

// channelID reads a channel field that is an id or an object with one.
func channelID(raw json.RawMessage) string {
	var id string
	if json.Unmarshal(raw, &id) == nil {
		return id
	}
	var obj struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(raw, &obj) == nil {
		return obj.ID
	}
	return ""
}
