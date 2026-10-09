package normalize

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestFlattenBlocks(t *testing.T) {
	blocks := json.RawMessage(`[
		{"type":"header","text":{"type":"plain_text","text":"Deploy done"}},
		{"type":"section","text":{"type":"mrkdwn","text":"by <@U1>"},"fields":[{"type":"mrkdwn","text":"*env*\nprod"},{"type":"plain_text","text":"ok"}]},
		{"type":"divider"},
		{"type":"image","image_url":"https://x.test/i.png","alt_text":"pic"},
		{"type":"context","elements":[{"type":"image","image_url":"https://x.test/a.png","alt_text":"a"},{"type":"mrkdwn","text":"ctx one"},{"type":"plain_text","text":"ctx two"}]},
		{"type":"actions","elements":[{"type":"button","text":{"type":"plain_text","text":"Go"}}]},
		{"type":"rich_text","elements":[
			{"type":"rich_text_section","elements":[{"type":"text","text":"hi "},{"type":"user","user_id":"U2"},{"type":"text","text":" see "},
				{"type":"link","url":"https://y.test","text":"site"},{"type":"text","text":" and "},{"type":"link","url":"https://z.test"},
				{"type":"emoji","name":"tada"},{"type":"channel","channel_id":"C1"},{"type":"usergroup","usergroup_id":"S1"},{"type":"broadcast","range":"here"},
				{"type":"date","timestamp":1700000000,"fallback":"Nov 14"}]},
			{"type":"rich_text_list","style":"bullet","elements":[
				{"type":"rich_text_section","elements":[{"type":"text","text":"one"}]},
				{"type":"rich_text_section","elements":[{"type":"text","text":"two"}]}]},
			{"type":"rich_text_preformatted","elements":[{"type":"text","text":"code"}]},
			{"type":"rich_text_quote","elements":[{"type":"text","text":"quoted"}]}
		]}
	]`)
	assert.Equal(t, "Deploy done\nby <@U1>\n*env*\nprod\nok\nctx one ctx two\n"+
		"hi <@U2> see <https://y.test|site> and <https://z.test>:tada:<#C1><!subteam^S1><!here>Nov 14\n- one\n- two\ncode\nquoted",
		FlattenBlocks(blocks))
	assert.Empty(t, FlattenBlocks(nil))
	assert.Empty(t, FlattenBlocks(json.RawMessage(`{"not":"a list"}`)))
	assert.Empty(t, FlattenBlocks(json.RawMessage(`[{"type":"divider"}]`)))

	mentions, links := References(FlattenBlocks(blocks))
	require.Len(t, mentions, 5)
	assert.Equal(t, []wire.Link{{URL: "https://y.test", Label: "site"}, {URL: "https://z.test"}}, links)
}
