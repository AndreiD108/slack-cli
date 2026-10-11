package normalize

import (
	"encoding/json"
	"html"
	"maps"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// DraftBlocks converts Slack mrkdwn input into editable native rich text.
// Existing draft blocks must be retained verbatim, not round-tripped here.
func DraftBlocks(text string) (json.RawMessage, error) {
	elements := []map[string]any{}
	for len(text) > 0 {
		start := strings.Index(text, "```")
		if start < 0 {
			elements = append(elements, draftSections(text)...)
			break
		}
		end := strings.Index(text[start+3:], "```")
		if end < 0 {
			elements = append(elements, draftSections(text)...)
			break
		}
		elements = append(elements, draftSections(text[:start])...)
		code := text[start+3 : start+3+end]
		elements = append(elements, map[string]any{"type": "rich_text_preformatted", "elements": []map[string]any{{"type": "text", "text": html.UnescapeString(code)}}})
		text = text[start+3+end+3:]
	}
	return json.Marshal([]map[string]any{{"type": "rich_text", "elements": elements}})
}

var draftListLine = regexp.MustCompile(`^( *)(?:([-*]) |([0-9]+)\. )(.*)$`)

func draftSections(text string) []map[string]any {
	out := []map[string]any{}
	lines := strings.Split(text, "\n")
	for i := 0; i < len(lines); {
		if strings.HasPrefix(lines[i], ">") || strings.HasPrefix(lines[i], "&gt;") {
			quoted := []string{}
			for i < len(lines) && (strings.HasPrefix(lines[i], ">") || strings.HasPrefix(lines[i], "&gt;")) {
				line := strings.TrimPrefix(strings.TrimPrefix(lines[i], "&gt;"), ">")
				quoted = append(quoted, strings.TrimPrefix(line, " "))
				i++
			}
			out = append(out, map[string]any{"type": "rich_text_quote", "elements": draftRuns(strings.Join(quoted, "\n"), nil)})
			continue
		}
		if match := draftListLine.FindStringSubmatch(lines[i]); match != nil {
			style := "bullet"
			if match[3] != "" {
				style = "ordered"
			}
			indent := len(match[1]) / 2
			items := []map[string]any{}
			for i < len(lines) {
				m := draftListLine.FindStringSubmatch(lines[i])
				if m == nil || len(m[1])/2 != indent || (m[3] != "") != (style == "ordered") {
					break
				}
				items = append(items, map[string]any{"type": "rich_text_section", "elements": draftRuns(m[4], nil)})
				i++
			}
			list := map[string]any{"type": "rich_text_list", "style": style, "indent": indent, "elements": items}
			if style == "ordered" {
				start, _ := strconv.Atoi(match[3])
				if start > 1 {
					list["offset"] = start - 1
				}
			}
			out = append(out, list)
			continue
		}
		start := i
		i++
		for i < len(lines) && !strings.HasPrefix(lines[i], ">") && !strings.HasPrefix(lines[i], "&gt;") && !draftListLine.MatchString(lines[i]) {
			i++
		}
		paragraph := strings.Join(lines[start:i], "\n")
		if paragraph != "" {
			out = append(out, map[string]any{"type": "rich_text_section", "elements": draftRuns(paragraph, nil)})
		}
	}
	return out
}

var draftEmoji = regexp.MustCompile(`^:([a-zA-Z0-9_+\-]+):`)

func draftRuns(text string, style map[string]bool) []map[string]any {
	out := []map[string]any{}
	var plain strings.Builder
	add := func(run map[string]any) {
		if len(style) > 0 {
			run["style"] = maps.Clone(style)
		}
		out = append(out, run)
	}
	flush := func() {
		if plain.Len() > 0 {
			add(map[string]any{"type": "text", "text": html.UnescapeString(plain.String())})
			plain.Reset()
		}
	}
	for i := 0; i < len(text); {
		if text[i] == '<' {
			if end := strings.IndexByte(text[i:], '>'); end >= 0 {
				if run := draftReference(text[i+1 : i+end]); run != nil {
					flush()
					add(run)
					i += end + 1
					continue
				}
			}
		}
		if text[i] == ':' {
			if m := draftEmoji.FindStringSubmatch(text[i:]); m != nil {
				flush()
				add(map[string]any{"type": "emoji", "name": m[1]})
				i += len(m[0])
				continue
			}
		}
		if strings.HasPrefix(text[i:], "https://") || strings.HasPrefix(text[i:], "http://") {
			end := i
			for end < len(text) && !strings.ContainsRune(" \t\r\n<>*~`", rune(text[end])) {
				end++
			}
			url := strings.TrimRight(text[i:end], ".,;!?")
			if url != "" {
				flush()
				add(map[string]any{"type": "link", "url": html.UnescapeString(url)})
				i += len(url)
				continue
			}
		}
		marker := text[i]
		name := map[byte]string{'*': "bold", '_': "italic", '~': "strike", '`': "code"}[marker]
		if name != "" && !style[name] && draftOpens(text, i) {
			for end := i + 1; end < len(text); end++ {
				if text[end] != marker || end == i+1 || !draftCloses(text, end) {
					continue
				}
				flush()
				inner := text[i+1 : end]
				nested := maps.Clone(style)
				if nested == nil {
					nested = map[string]bool{}
				}
				nested[name] = true
				if name == "code" {
					out = append(out, map[string]any{"type": "text", "text": html.UnescapeString(inner), "style": nested})
				} else {
					out = append(out, draftRuns(inner, nested)...)
				}
				i = end + 1
				name = ""
				break
			}
			if name == "" {
				continue
			}
		}
		plain.WriteByte(text[i])
		i++
	}
	flush()
	return out
}

func draftOpens(text string, i int) bool {
	if i+1 == len(text) {
		return false
	}
	next, _ := utf8.DecodeRuneInString(text[i+1:])
	if unicode.IsSpace(next) {
		return false
	}
	if i == 0 {
		return true
	}
	previous, _ := utf8.DecodeLastRuneInString(text[:i])
	return !unicode.IsLetter(previous) && !unicode.IsDigit(previous)
}

func draftCloses(text string, i int) bool {
	previous, _ := utf8.DecodeLastRuneInString(text[:i])
	if unicode.IsSpace(previous) {
		return false
	}
	if i+1 == len(text) {
		return true
	}
	next, _ := utf8.DecodeRuneInString(text[i+1:])
	return !unicode.IsLetter(next) && !unicode.IsDigit(next)
}

func draftReference(token string) map[string]any {
	target, label, _ := strings.Cut(token, "|")
	run := map[string]any{}
	switch {
	case strings.HasPrefix(target, "@") && len(target) > 1:
		run["type"] = "user"
		run["user_id"] = target[1:]
	case strings.HasPrefix(target, "#") && len(target) > 1:
		run["type"] = "channel"
		run["channel_id"] = target[1:]
	case target == "!here" || target == "!channel" || target == "!everyone":
		run["type"] = "broadcast"
		run["range"] = target[1:]
	case strings.HasPrefix(target, "!subteam^"):
		run["type"] = "usergroup"
		run["usergroup_id"] = strings.TrimPrefix(target, "!subteam^")
	case strings.HasPrefix(target, "!date^"):
		parts := strings.Split(target, "^")
		if len(parts) < 3 {
			return nil
		}
		stamp, err := strconv.ParseInt(parts[1], 10, 64)
		if err != nil {
			return nil
		}
		run["type"] = "date"
		run["timestamp"] = stamp
		run["format"] = parts[2]
		run["fallback"] = html.UnescapeString(label)
		if len(parts) > 3 {
			run["url"] = html.UnescapeString(parts[3])
		}
	case strings.Contains(target, ":"):
		run["type"] = "link"
		run["url"] = html.UnescapeString(target)
		if label != "" {
			run["text"] = html.UnescapeString(label)
		}
	default:
		return nil
	}
	return run
}
