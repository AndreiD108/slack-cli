package normalize

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestTextFoldsBlockOnlyReferences(t *testing.T) {
	rich := json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[` +
		`{"type":"text","text":"hi "},{"type":"user","user_id":"U1"},{"type":"user","user_id":"U3"},` +
		`{"type":"link","url":"https://x.test","text":"site"},{"type":"link","url":"https://y.test"}]}]}]`)
	assert.Equal(t, "hi <@U1> <https://x.test|site>\n<@U3> <https://y.test>", Text("hi <@U1> <https://x.test|site>", rich),
		"block-only references appended once, mentions then links")
	assert.Equal(t, "hi <@U1> <https://x.test|site>", Text("hi <@U1> <https://x.test|site>", json.RawMessage(`[{"type":"rich_text","elements":[{"type":"rich_text_section","elements":[{"type":"user","user_id":"U1"}]}]}]`)),
		"nothing new in the blocks: text unchanged")
	assert.Equal(t, "hi <@U1><@U3><https://x.test|site><https://y.test>", Text("", rich), "empty text: the flattened blocks, which already carry the tokens")
	assert.Equal(t, "plain", Text("plain", nil))
	assert.Empty(t, Text("", json.RawMessage(`[{"type":"divider"}]`)))

	section := json.RawMessage(`[{"type":"section","text":{"type":"mrkdwn","text":"see <#C1|ops> <!subteam^S1|@devs> <!here>"}}]`)
	assert.Equal(t, "Deploy done\n<#C1|ops> <!subteam^S1|@devs> <!here>", Text("Deploy done", section), "mrkdwn text objects keep their labels")
	mentions, links := References(Text("Deploy done", section))
	assert.Equal(t, []wire.Mention{
		{Type: wire.MentionChannel, ID: "C1", Name: "ops"},
		{Type: wire.MentionUsergroup, ID: "S1", Name: "devs"},
		{Type: wire.MentionBroadcast, ID: "here"},
	}, mentions)
	assert.Nil(t, links)
}
