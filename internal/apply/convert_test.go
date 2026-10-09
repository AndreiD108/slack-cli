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
