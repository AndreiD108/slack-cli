package normalize

import (
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

var token = regexp.MustCompile(`<([^<>|]+)(?:\|([^<>]*))?>`)

// References finds the mentions and links in mrkdwn text, each once, in
// order of appearance. A channel or usergroup mention carries its label as
// Name.
func References(text string) ([]wire.Mention, []wire.Link) {
	c := collector{seen: map[string]bool{}}
	c.mrkdwn(text)
	return c.mentions, c.links
}

// Text is the text column of a message: Slack's text, else the flattened
// blocks; a mention or link the blocks carry but the text does not is
// appended as a mrkdwn token, so References finds it in the text alone.
func Text(text string, blocks json.RawMessage) string {
	if text == "" {
		text = FlattenBlocks(blocks)
	}
	if len(blocks) == 0 {
		return text
	}
	c := collector{seen: map[string]bool{}}
	c.mrkdwn(text)
	mentions, links := len(c.mentions), len(c.links)
	c.blocks(blocks)
	var tokens []string
	for _, m := range c.mentions[mentions:] {
		tokens = append(tokens, mentionToken(m))
	}
	for _, l := range c.links[links:] {
		tokens = append(tokens, linkToken(l))
	}
	if len(tokens) == 0 {
		return text
	}
	return strings.TrimSpace(text + "\n" + strings.Join(tokens, " "))
}

func mentionToken(m wire.Mention) string {
	switch m.Type {
	case wire.MentionUser:
		return "<@" + m.ID + ">"
	case wire.MentionChannel:
		if m.Name != "" {
			return "<#" + m.ID + "|" + m.Name + ">"
		}
		return "<#" + m.ID + ">"
	case wire.MentionUsergroup:
		if m.Name != "" {
			return "<!subteam^" + m.ID + "|@" + m.Name + ">"
		}
		return "<!subteam^" + m.ID + ">"
	default:
		return "<!" + m.ID + ">"
	}
}

func linkToken(l wire.Link) string {
	if l.Label != "" {
		return "<" + l.URL + "|" + l.Label + ">"
	}
	return "<" + l.URL + ">"
}

// collector gathers mentions and links, each once.
type collector struct {
	mentions []wire.Mention
	links    []wire.Link
	seen     map[string]bool
}

func (c *collector) mention(kind, id, label string) {
	if id != "" && !c.seen[kind+" "+id] {
		c.seen[kind+" "+id] = true
		c.mentions = append(c.mentions, wire.Mention{Type: kind, ID: id, Name: label})
	}
}

func (c *collector) link(url, label string) {
	if url != "" && !c.seen["link "+url] {
		c.seen["link "+url] = true
		c.links = append(c.links, wire.Link{URL: url, Label: label})
	}
}

func (c *collector) mrkdwn(text string) {
	for _, t := range token.FindAllStringSubmatch(text, -1) {
		target, label := t[1], t[2]
		switch {
		case strings.HasPrefix(target, "@"):
			c.mention(wire.MentionUser, target[1:], "")
		case strings.HasPrefix(target, "#"):
			c.mention(wire.MentionChannel, target[1:], label)
		case strings.HasPrefix(target, "!subteam^"):
			c.mention(wire.MentionUsergroup, strings.TrimPrefix(target, "!subteam^"), strings.TrimPrefix(label, "@"))
		case target == "!here" || target == "!channel" || target == "!everyone":
			c.mention(wire.MentionBroadcast, target[1:], "")
		case strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:"):
			c.link(target, label)
		}
	}
}

// blocks walks rich-text elements and mrkdwn text objects anywhere in the
// block tree.
func (c *collector) blocks(blocks json.RawMessage) {
	var v any
	if json.Unmarshal(blocks, &v) != nil {
		return
	}
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			switch str(x, "type") {
			case "user":
				c.mention(wire.MentionUser, str(x, "user_id"), "")
			case "channel":
				c.mention(wire.MentionChannel, str(x, "channel_id"), "")
			case "usergroup":
				c.mention(wire.MentionUsergroup, str(x, "usergroup_id"), "")
			case "broadcast":
				c.mention(wire.MentionBroadcast, str(x, "range"), "")
			case "link":
				c.link(str(x, "url"), str(x, "text"))
			case "mrkdwn":
				c.mrkdwn(str(x, "text"))
			}
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k])
			}
		}
	}
	walk(v)
}
