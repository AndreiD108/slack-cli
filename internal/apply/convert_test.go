package apply

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestBotPostIsABotMessageWithoutConversationAttachments(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	card := map[string]any{"title": "[FIRING:1] HighErrorRate", "title_link": "https://alerts.example.test/", "text": "5xx rate"}
	link := map[string]any{"title": "Docs", "original_url": "https://docs.example.test/", "service_name": "docs.example.test"}
	for _, c := range []struct {
		ts    string
		extra []any
		want  bool
	}{
		{"1700000000.000001", []any{"user", "", "bot_id", "B1", "text", "", "attachments", []any{card}}, true},
		{"1700000000.000002", []any{"user", "", "subtype", "bot_message", "text", "Master upgraded"}, true},
		{"1700000000.000003", []any{"bot_id", "B2", "text", "pod failed"}, true}, // a bot user's post
		{"1700000000.000004", []any{"user", "", "bot_id", "B1", "text", "", "attachments", []any{card, link}}, false},
		{"1700000000.000005", nil, false},
		{"1700000000.000006", []any{"attachments", []any{card}}, false}, // a member's card
	} {
		f.apply(KindMessage, msg("C1", c.ts, "hi", c.extra...))
		assert.Equal(t, c.want, f.message("C1", c.ts).BotPost, "ts %s", c.ts)
	}
}

func TestMessageRowStoresContentColumns(t *testing.T) {
	f := newFixture(t)
	f.channel("C1", "1000000000.000000")
	blocks := []any{map[string]any{"type": "rich_text", "elements": []any{map[string]any{"type": "rich_text_section", "elements": []any{
		map[string]any{"type": "user", "user_id": "U9"},
	}}}}}
	f.apply(KindMessage, msg("C1", "1700000000.000001", "hi <@U1>", "bot_id", "B1", "username", "deploys",
		"bot_profile", map[string]any{"name": "Deploy Bot"}, "blocks", blocks, "attachments", []any{map[string]any{"title": "T", "color": "ff0000"}}))
	m := f.message("C1", "1700000000.000001")
	assert.Equal(t, "hi <@U1>\n<@U9>", m.Text, "block-only mentions folded into the text")
	assert.Equal(t, "Deploy Bot", m.BotName, "profile name before username")
	assert.JSONEq(t, `[{"kind":"card","title":"T"}]`, string(m.Attachments))
	assert.Equal(t, int64(1), m.Revision)

	f.apply(KindMessage, msg("C1", "1700000000.000001", "hi <@U1>", "bot_id", "B1", "username", "deploys",
		"bot_profile", map[string]any{"name": "Deploy Bot"}, "blocks", blocks, "attachments", []any{map[string]any{"title": "T", "color": "00ff00"}},
		"client_msg_id", "fresh", "team", "T1"))
	assert.Equal(t, int64(1), f.message("C1", "1700000000.000001").Revision, "Slack metadata outside the content columns is not a change")

	f.apply(KindMessage, msg("C1", "1700000000.000002", "", "blocks", []any{map[string]any{"type": "section", "text": map[string]any{"type": "mrkdwn", "text": "only blocks"}}}))
	plain := f.message("C1", "1700000000.000002")
	assert.Equal(t, "only blocks", plain.Text, "empty text takes the flattened blocks")
	assert.Empty(t, plain.BotName)
	assert.Nil(t, plain.Attachments)
}
