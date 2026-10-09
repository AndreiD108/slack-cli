package normalize

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestMessageContent(t *testing.T) {
	got := Message(json.RawMessage(`{"text":"","bot_id":"B1","username":" alerts ","bot_profile":{"name":"Alertbot"},
		"blocks":[{"type":"section","text":{"type":"mrkdwn","text":"ping <@U2>"}}],
		"attachments":[{"title":"T","color":"ff0000"},{"image_url":"https://x.test/i.png"}]}`))
	assert.Equal(t, Content{Text: "ping <@U2>", BotName: "Alertbot", Attachments: []wire.Attachment{{Kind: wire.AttachmentCard, Title: "T"}}}, got)
	assert.Equal(t, "alerts", Message(json.RawMessage(`{"username":" alerts "}`)).BotName, "username when the profile has no name")
	assert.Equal(t, Content{}, Message(json.RawMessage(`not json`)))

	assert.Nil(t, AttachmentsJSON(nil), "no attachments: NULL column")
	column := AttachmentsJSON(got.Attachments)
	assert.JSONEq(t, `[{"kind":"card","title":"T"}]`, string(column))
	assert.Equal(t, got.Attachments, DecodeAttachments(column))
	assert.Nil(t, DecodeAttachments(nil))
	assert.Nil(t, DecodeAttachments(json.RawMessage(`[]`)))
	assert.Nil(t, DecodeAttachments(json.RawMessage(`junk`)))
}
