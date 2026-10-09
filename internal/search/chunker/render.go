package chunker

import (
	"strings"
)

var entities = strings.NewReplacer("&lt;", "<", "&gt;", ">", "&amp;", "&")

// Render is one message's line group: "@author: text", Slack markup turned
// into plain text, then one line per attached file name. name resolves a
// mentioned user id to a display name; "" keeps the id.
func Render(author, text string, files []string, name func(id string) string) string {
	var b strings.Builder
	b.WriteString("@")
	b.WriteString(author)
	b.WriteString(":")
	if body := plain(text, name); body != "" {
		b.WriteString(" ")
		b.WriteString(body)
	}
	for _, f := range files {
		b.WriteString("\n")
		b.WriteString(f)
	}
	return b.String()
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
