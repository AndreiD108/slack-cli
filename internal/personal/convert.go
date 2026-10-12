package personal

import (
	"encoding/json"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// SavedItem maps a Later item to its row; a reminder's text comes from its
// rich-text description.
func SavedItem(s *slackapi.SavedItem) userstate.SavedItem {
	return userstate.SavedItem{
		ItemType: s.ItemType, ItemID: s.ItemID, TS: s.TS, State: s.State, TodoState: s.TodoState,
		Archived: s.IsArchived, Text: richText(s.Description), DateCreated: s.DateCreated, DateDue: s.DateDue,
		DateCompleted: s.DateCompleted, DateUpdated: s.DateUpdated, Raw: s.Raw,
	}
}

// Section maps a listed section to its row; Truncated when Slack's page of
// its channels has more after it.
func Section(s *slackapi.ChannelSection) userstate.Section {
	out := userstate.Section{
		ID: s.ID, Name: s.Name, Type: s.Type, Emoji: s.Emoji, LastUpdated: s.LastUpdated,
		Truncated: s.ChannelIDs.Cursor != "", Channels: s.ChannelIDs.IDs,
	}
	if s.NextID != nil {
		out.NextID = *s.NextID
	}
	return out
}

// richText flattens rich-text blocks or elements to plain text; "" when raw
// is empty or not JSON.
func richText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return ""
	}
	var b strings.Builder
	flatten(&b, v)
	return b.String()
}

func flatten(b *strings.Builder, v any) {
	switch n := v.(type) {
	case []any:
		for _, e := range n {
			flatten(b, e)
		}
	case map[string]any:
		str := func(k string) string { s, _ := n[k].(string); return s }
		switch str("type") {
		case "text":
			b.WriteString(str("text"))
		case "link":
			if t := str("text"); t != "" {
				b.WriteString(t)
			} else {
				b.WriteString(str("url"))
			}
		case "user":
			b.WriteString("<@" + str("user_id") + ">")
		case "channel":
			b.WriteString("<#" + str("channel_id") + ">")
		case "emoji":
			b.WriteString(":" + str("name") + ":")
		default:
			if s, ok := n["text"].(string); ok {
				b.WriteString(s)
			}
			flatten(b, n["elements"])
		}
	}
}
