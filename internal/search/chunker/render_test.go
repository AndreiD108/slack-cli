package chunker

import (
	"testing"

	"github.com/stretchr/testify/assert"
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
		assert.Equal(t, c.want, Render("bob", c.text, c.files, name), c.text)
	}
}
