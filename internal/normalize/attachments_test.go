package normalize

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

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
