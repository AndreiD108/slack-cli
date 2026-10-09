package chunker

import (
	"strings"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

var entities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")

// Render is one message's line group: "@author: text", Slack markup turned
// into plain text; then each attachment's title, text, and "label: value"
// fields, one per line; then one line per attached file name. A message
// with none of these renders to "": it is not content. name resolves a
// mentioned user id to a display name; "" keeps the id.
func Render(author, text string, attachments []wire.Attachment, files []string, name func(id string) string) string {
	var lines []string
	add := func(s string) {
		if s = plain(s, name); s != "" {
			lines = append(lines, s)
		}
	}
	for _, a := range attachments {
		add(a.Title)
		add(a.Text)
		for _, f := range a.Fields {
			if f.Label != "" {
				add(f.Label + ": " + f.Value)
			} else {
				add(f.Value)
			}
		}
	}
	for _, f := range files {
		add(f)
	}
	body := plain(text, name)
	if body == "" && len(lines) == 0 {
		return ""
	}
	head := "@" + author + ":"
	if body != "" {
		head += " " + body
	}
	return strings.Join(append([]string{head}, lines...), "\n")
}

// plain resolves <...> references: user and channel mentions, special
// mentions, and links, then decodes Slack's three escapes.
func plain(text string, name func(string) string) string {
	var b strings.Builder
	for {
		open := strings.IndexByte(text, '<')
		if open < 0 {
			break
		}
		end := strings.IndexByte(text[open:], '>')
		if end < 0 {
			break
		}
		b.WriteString(entities.Replace(text[:open]))
		b.WriteString(entities.Replace(reference(text[open+1:open+end], name)))
		text = text[open+end+1:]
	}
	b.WriteString(entities.Replace(text))
	return strings.TrimSpace(b.String())
}

func reference(ref string, name func(string) string) string {
	target, label, _ := strings.Cut(ref, "|")
	switch {
	case strings.HasPrefix(target, "@"):
		if n := name(target[1:]); n != "" {
			return "@" + n
		}
		if label != "" {
			return "@" + strings.TrimPrefix(label, "@")
		}
		return target
	case strings.HasPrefix(target, "#"):
		if label != "" {
			return "#" + label
		}
		return target
	case strings.HasPrefix(target, "!"):
		if label != "" {
			return label
		}
		special, _, _ := strings.Cut(target[1:], "^")
		return "@" + special
	case label == "" || strings.Contains(target, label):
		return strings.TrimPrefix(target, "mailto:")
	default:
		return label + " (" + target + ")"
	}
}
