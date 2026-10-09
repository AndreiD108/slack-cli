package chunker

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

func TestRender(t *testing.T) {
	names := map[string]string{"U1": "alice"}
	name := func(id string) string { return names[id] }
	cases := []struct {
		text  string
		files []string
		want  string
	}{
		{"hello <@U1>", nil, "@bob: hello @alice"},
		{"cc <@U2|carol> <@U3>", nil, "@bob: cc @carol @U3"},
		{"see <#C1|general> and <#C2>", nil, "@bob: see #general and #C2"},
		{"<!here> <!channel> <!subteam^S1|@devs> <!date^1700000000^{date}|Nov 14>", nil, "@bob: @here @channel @devs Nov 14"},
		{
			"<https://example.com/a|the doc> <https://example.com> <https://x.io|x.io>", nil,
			"@bob: the doc (https://example.com/a) https://example.com https://x.io",
		},
		{"<mailto:a@b.co|a@b.co>", nil, "@bob: a@b.co"},
		{"a &lt;b&gt; &amp;amp; c", nil, "@bob: a <b> &amp; c"},
		{"broken <tag", nil, "@bob: broken <tag"},
		{"report", []string{"q3.pdf", "chart.png"}, "@bob: report\nq3.pdf\nchart.png"},
		{"", []string{"q3.pdf"}, "@bob:\nq3.pdf"},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, Render("bob", c.text, nil, c.files, name), c.text)
	}
}

func TestRenderAttachments(t *testing.T) {
	name := func(string) string { return "" }
	card := wire.Attachment{
		Kind: wire.AttachmentCard, Title: "[FIRING:1] HighErrorRate", URL: "https://alerts.example.test/",
		Text: "*Alert:* HighErrorRate\n*Graph:* <https://g.example.test/x|:chart:>", Footer: "Grafana",
	}
	fields := wire.Attachment{
		Kind: wire.AttachmentCard, Title: "9k2m7xpq",
		Fields: []wire.AttachmentField{{Label: "Application", Value: "Nightly Export"}, {Value: "*Status*: failed"}},
	}
	link := wire.Attachment{Kind: wire.AttachmentLink, Title: "Docs", URL: "https://docs.example.test/", Service: "docs"}
	cases := []struct {
		text        string
		attachments []wire.Attachment
		files       []string
		want        string
	}{
		{
			"",
			[]wire.Attachment{card},
			nil,
			"@bob:\n[FIRING:1] HighErrorRate\n*Alert:* HighErrorRate\n*Graph:* :chart: (https://g.example.test/x)",
		},
		{
			"look",
			[]wire.Attachment{fields, link},
			[]string{"a.png"},
			"@bob: look\n9k2m7xpq\nApplication: Nightly Export\n*Status*: failed\nDocs\na.png",
		},
		{"", []wire.Attachment{{Kind: wire.AttachmentCard, URL: "https://only.example.test/"}}, nil, ""},
		{"", nil, nil, ""},
		{" ", nil, nil, ""},
	}
	for _, c := range cases {
		assert.Equal(t, c.want, Render("bob", c.text, c.attachments, c.files, name), c.text)
	}
}
