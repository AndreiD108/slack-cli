// Package normalize turns a Slack message's JSON into the content the store
// keeps: text with the blocks folded in, the bot's name, and attachment
// summaries. Blocks and raw attachments are never stored; the store's write
// path and the migration that backfills older rows both come through here.
package normalize

import (
	"encoding/json"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// Content is the stored content of one message.
type Content struct {
	// Text is Slack's text, else the flattened blocks, with block-only
	// mentions and links appended as mrkdwn tokens (see Text).
	Text string
	// BotName is a bot message's display name: the bot profile's name, else
	// the per-message username; "" for a member's message.
	BotName string
	// Attachments are the summaries of the message's attachments; nil when
	// none has content.
	Attachments []wire.Attachment
}

// message is the part of a Slack message the content derives from.
type message struct {
	Text        string          `json:"text"`
	Blocks      json.RawMessage `json:"blocks"`
	Attachments json.RawMessage `json:"attachments"`
	Username    string          `json:"username"`
	BotProfile  struct {
		Name string `json:"name"`
	} `json:"bot_profile"`
}

// Message derives the stored content from a Slack message's JSON. Malformed
// JSON yields empty content.
func Message(raw json.RawMessage) Content {
	var m message
	_ = json.Unmarshal(raw, &m)
	return Content{
		Text:        Text(m.Text, m.Blocks),
		BotName:     BotName(m.BotProfile.Name, m.Username),
		Attachments: Attachments(m.Attachments),
	}
}

// BotName is the one precedence order for a bot's display name: the bot
// profile's name, else the per-message username, both trimmed.
func BotName(profileName, username string) string {
	return firstOf(strings.TrimSpace(profileName), strings.TrimSpace(username))
}

// AttachmentsJSON encodes summaries for the attachments column: nil when
// there are none, so the column stays NULL.
func AttachmentsJSON(attachments []wire.Attachment) json.RawMessage {
	if len(attachments) == 0 {
		return nil
	}
	b, _ := json.Marshal(attachments)
	return b
}

// DecodeAttachments reads the attachments column; nil for NULL or junk.
func DecodeAttachments(column json.RawMessage) []wire.Attachment {
	if len(column) == 0 {
		return nil
	}
	var out []wire.Attachment
	if json.Unmarshal(column, &out) != nil || len(out) == 0 {
		return nil
	}
	return out
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
