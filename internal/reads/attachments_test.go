package reads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AndreiD108/slack-cli/internal/fakeslack"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// TestAttachmentsSummarizeEveryKind runs the fixture with one attachment per
// kind the summarizer handles: an Alertmanager card, a fields-only card, a
// pretext card, a Grafana card with a footer, a blocks-only card, a link
// unfurl, a quoted message, an app unfurl, and an image-only attachment.
func TestAttachmentsSummarizeEveryKind(t *testing.T) {
	got := Attachments(fakeslack.Fixture("attachments.json"))
	assert.Equal(t, []wire.Attachment{
		{
			Kind: wire.AttachmentCard, Title: "[FIRING:1] HighErrorRate (api prod)",
			URL:  "https://alerts.example.test/#/alerts?receiver=slack",
			Text: "*Alert:* HighErrorRate - `critical`\n*Description:* 5xx rate above 5% for 10m\n*Details:*\n  • *service:* `api`\n  • *env:* `prod`",
		},
		{
			Kind: wire.AttachmentCard, Title: "9k2m7xpq", URL: "https://admin.example.test/#!/orders/9k2m7xpq",
			Fields: []wire.AttachmentField{
				{Value: "*Application*: _Nightly Export_"}, {Value: "*Duration*: _9m10s_"}, {Label: "Owner", Value: "Mx Example Person"},
			},
		},
		{
			Kind: wire.AttachmentCard, Title: "Status Page uptime failure",
			URL:  "https://console.example.test/monitoring/alerting/policies/1234",
			Text: "Failure of uptime check_id status-page\nAn uptime check on project example-123 is failing.",
		},
		{
			Kind: wire.AttachmentCard, Title: "[RESOLVED] (High Error Count prod)", URL: "https://grafana.example.test/alerting/list",
			Text:   "**Resolved**\n\nValue: [no value]\nLabels:\n - alertname = High Error Count\nSource: <https://grafana.example.test/alerting/view?orgId=1>",
			Footer: "Grafana v10.0.0",
		},
		{
			Kind: wire.AttachmentCard,
			Text: "Example Site is DOWN\n*Message*\nTimeout\n*Time (UTC)*\n2026-10-09 10:00:00",
		},
		{
			Kind: wire.AttachmentLink, Title: "Example Cloud Console", Service: "console.example.test",
			URL:  "https://console.example.test/incidents/0.abc?project=example-123",
			Text: "Example Cloud lets you build, deploy, and scale applications.",
		},
		{
			Kind: wire.AttachmentQuote, URL: "https://acme.slack.com/archives/C0QUOTE/p1700000000000100",
			Text:   "Error on *Nightly Build*\n*Build ID*\n ab12cd",
			Author: "build-bot", Conversation: "C0QUOTE", TS: "1700000000.000100", Footer: "Posted in <#C0QUOTE|ops>",
		},
		{
			Kind: wire.AttachmentApp, URL: "https://tracker.example.test/browse/TECH-1",
			Text: "*<https://tracker.example.test/browse/TECH-1|TECH-1 Fix the thing>*\nStatus: *In Review* Type: *story* Assignee: *Pat Example*",
		},
	}, got, "the image-only attachment is dropped")
}

func TestAttachmentsEdgeCases(t *testing.T) {
	assert.Nil(t, Attachments(nil))
	assert.Nil(t, Attachments(json.RawMessage(`null`)))
	assert.Nil(t, Attachments(json.RawMessage(`not json`)))
	assert.Nil(t, Attachments(json.RawMessage(`[{"color":"ff0000"},{"fallback":"   "}]`)), "nothing of content")
	got := Attachments(json.RawMessage(`[{"fallback":"only a fallback"},{"title":"T","footer":"T"},{"app_id":"A1","title":"x","service_name":"Tracker","footer":"Tracker"},{"title":7,"text":"typed"},{"original_url":"https://w.test/a","title":"A","author_name":"Wiki","media_type":"external_link"}]`))
	assert.Equal(t, []wire.Attachment{
		{Kind: wire.AttachmentCard, Text: "only a fallback"},
		{Kind: wire.AttachmentCard, Title: "T"},
		{Kind: wire.AttachmentApp, Title: "x", Service: "Tracker"},
		{Kind: wire.AttachmentCard, Text: "typed"},
		{Kind: wire.AttachmentLink, Title: "A", URL: "https://w.test/a", Service: "Wiki"},
	}, got, "fallback is the last resort; a footer repeating the title or service is dropped; a field of the wrong type is skipped; a link without service_name takes author_name")
}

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

	mentions, links := references("", blocks)
	require.Len(t, mentions, 5)
	assert.Equal(t, []wire.Link{{URL: "https://y.test", Label: "site"}, {URL: "https://z.test"}}, links)
}
