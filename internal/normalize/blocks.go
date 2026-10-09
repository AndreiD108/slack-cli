package normalize

import (
	"encoding/json"
	"strings"
)

// FlattenBlocks renders Slack blocks (a message's or an attachment's) as
// mrkdwn text: header and section text, section fields, context text, and
// rich text runs, one block per line. Users, channels, links, and
// broadcasts render as mrkdwn tokens, so references finds them. Images,
// dividers, buttons, and other layout elements leave no text.
func FlattenBlocks(blocks json.RawMessage) string {
	var v []any
	if len(blocks) == 0 || json.Unmarshal(blocks, &v) != nil {
		return ""
	}
	var lines []string
	for _, b := range v {
		if line := strings.TrimSpace(blockText(b)); line != "" {
			lines = append(lines, line)
		}
	}
	return strings.Join(lines, "\n")
}

// blockText renders one block.
func blockText(v any) string {
	b, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	switch str(b, "type") {
	case "header", "section":
		parts := []string{textObject(b["text"])}
		if fields, ok := b["fields"].([]any); ok {
			for _, f := range fields {
				parts = append(parts, textObject(f))
			}
		}
		return joinNonEmpty(parts, "\n")
	case "context":
		var parts []string
		if elements, ok := b["elements"].([]any); ok {
			for _, e := range elements {
				parts = append(parts, textObject(e))
			}
		}
		return joinNonEmpty(parts, " ")
	case "rich_text":
		return richText(b["elements"])
	}
	return ""
}

// textObject renders a text object: plain_text or mrkdwn; anything else
// (an image, for instance) renders as nothing.
func textObject(v any) string {
	o, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	switch str(o, "type") {
	case "plain_text", "mrkdwn":
		return str(o, "text")
	}
	return ""
}

// richText renders rich text elements: sections, quotes, preformatted
// blocks, and lists, each on its own line.
func richText(v any) string {
	elements, ok := v.([]any)
	if !ok {
		return ""
	}
	var lines []string
	for _, e := range elements {
		el, ok := e.(map[string]any)
		if !ok {
			continue
		}
		switch str(el, "type") {
		case "rich_text_section", "rich_text_quote", "rich_text_preformatted":
			lines = append(lines, richRuns(el["elements"]))
		case "rich_text_list":
			if items, ok := el["elements"].([]any); ok {
				for _, item := range items {
					if it, ok := item.(map[string]any); ok {
						lines = append(lines, "- "+richRuns(it["elements"]))
					}
				}
			}
		}
	}
	return joinNonEmpty(lines, "\n")
}

// richRuns renders the runs of one rich text section as mrkdwn.
func richRuns(v any) string {
	runs, ok := v.([]any)
	if !ok {
		return ""
	}
	var sb strings.Builder
	for _, r := range runs {
		run, ok := r.(map[string]any)
		if !ok {
			continue
		}
		switch str(run, "type") {
		case "text":
			sb.WriteString(str(run, "text"))
		case "emoji":
			sb.WriteString(":" + str(run, "name") + ":")
		case "user":
			sb.WriteString("<@" + str(run, "user_id") + ">")
		case "channel":
			sb.WriteString("<#" + str(run, "channel_id") + ">")
		case "usergroup":
			sb.WriteString("<!subteam^" + str(run, "usergroup_id") + ">")
		case "broadcast":
			sb.WriteString("<!" + str(run, "range") + ">")
		case "link":
			if text := str(run, "text"); text != "" && text != str(run, "url") {
				sb.WriteString("<" + str(run, "url") + "|" + text + ">")
			} else {
				sb.WriteString("<" + str(run, "url") + ">")
			}
		case "date":
			sb.WriteString(str(run, "fallback"))
		}
	}
	return sb.String()
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func joinNonEmpty(parts []string, sep string) string {
	kept := parts[:0]
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, sep)
}
