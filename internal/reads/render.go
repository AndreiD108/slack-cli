package reads

import (
	"context"
	"encoding/json"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// messageRaw is the part of a stored raw message records use.
type messageRaw struct {
	Attachments json.RawMessage `json:"attachments"`
	Username    string          `json:"username"`
	BotProfile  struct {
		Name string `json:"name"`
	} `json:"bot_profile"`
}

// MessageRecords maps rows of one conversation to wire records with reactions,
// files, mentions, links, attachments, author names, and permalinks; full
// adds what the compact record leaves out (--full).
func (r *Reader) MessageRecords(ctx context.Context, s Scope, conversation string, rows []store.Message, full bool) ([]wire.Message, error) {
	tss := make([]string, len(rows))
	for i, m := range rows {
		tss[i] = m.TS
	}
	reactions, err := r.Store.Reactions(ctx, s.TeamID, conversation, tss)
	if err != nil {
		return nil, err
	}
	files, err := r.Store.MessageFiles(ctx, s.TeamID, conversation, tss)
	if err != nil {
		return nil, err
	}
	out := make([]wire.Message, len(rows))
	var users, channels []string
	for i, m := range rows {
		out[i] = record(s, m, reactions[m.TS], files[m.TS], full)
		users = append(users, m.User)
		for _, x := range out[i].Mentions {
			switch x.Type {
			case wire.MentionUser:
				users = append(users, x.ID)
			case wire.MentionChannel:
				channels = append(channels, x.ID)
			}
		}
	}
	n, err := r.memberNames(ctx, s, users, nil)
	if err != nil {
		return nil, err
	}
	convNames := map[string]string{}
	if len(channels) > 0 {
		convs, err := r.Store.Conversations(ctx, s.TeamID, store.ConversationFilter{IDs: channels})
		if err != nil {
			return nil, err
		}
		for _, c := range convs {
			convNames[c.ID] = c.Name
		}
	}
	for i := range out {
		if u, ok := n.byID[out[i].Author.ID]; ok {
			out[i].Author.Name = displayName(u)
		}
		for j, x := range out[i].Mentions {
			switch x.Type {
			case wire.MentionUser:
				if u, ok := n.byID[x.ID]; ok {
					out[i].Mentions[j].Name = displayName(u)
				}
			case wire.MentionChannel:
				if name := convNames[x.ID]; name != "" {
					out[i].Mentions[j].Name = name
				}
			}
		}
	}
	return out, nil
}

// record builds one message's wire record. Text falls back to the flattened
// blocks when Slack sent none; a deleted message keeps no content.
func record(s Scope, m store.Message, reactions []store.Reaction, files []store.File, full bool) wire.Message {
	var raw messageRaw
	_ = json.Unmarshal(m.Raw, &raw)
	rec := wire.Message{
		Conversation: m.Conversation, TS: m.TS, ThreadTS: m.ThreadTS, ReplyCount: m.ReplyCount,
		LatestReply: m.LatestReply, Author: wire.MemberRef{ID: m.User, Name: firstOf(raw.BotProfile.Name, raw.Username)},
		Subtype: m.Subtype, Text: firstOf(m.Text, FlattenBlocks(m.Blocks)), Deleted: m.Deleted, EditedTS: m.EditedTS,
		Attachments: Attachments(raw.Attachments), Permalink: permalink(s, m),
	}
	rec.Mentions, rec.Links = references(m.Text, m.Blocks)
	for _, f := range files {
		file := wire.File{ID: f.ID, Name: firstOf(f.Name, f.Title), Mimetype: f.Mimetype, Size: f.Size}
		if full {
			file.Title, file.Permalink = f.Title, f.Permalink
		}
		rec.Files = append(rec.Files, file)
	}
	index := map[string]int{}
	for _, x := range reactions {
		i, ok := index[x.Name]
		if !ok {
			i = len(rec.Reactions)
			index[x.Name] = i
			rec.Reactions = append(rec.Reactions, wire.Reaction{Name: x.Name})
		}
		rec.Reactions[i].Count++
		if full {
			rec.Reactions[i].Members = append(rec.Reactions[i].Members, x.User)
		}
	}
	return rec
}

// permalink is the message's Slack web link; replies carry their thread.
func permalink(s Scope, m store.Message) string {
	link := "https://" + s.Workspace + "/archives/" + m.Conversation + "/p" + strings.Replace(m.TS, ".", "", 1)
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		link += "?thread_ts=" + m.ThreadTS + "&cid=" + m.Conversation
	}
	return link
}

var token = regexp.MustCompile(`<([^<>|]+)(?:\|([^<>]*))?>`)

// references finds the mentions and links in mrkdwn text and in blocks
// (rich-text elements and mrkdwn text objects), each once, in order of
// appearance.
func references(text string, blocks json.RawMessage) ([]wire.Mention, []wire.Link) {
	var mentions []wire.Mention
	var links []wire.Link
	seen := map[string]bool{}
	mention := func(kind, id, name string) {
		if id != "" && !seen[kind+" "+id] {
			seen[kind+" "+id] = true
			mentions = append(mentions, wire.Mention{Type: kind, ID: id, Name: name})
		}
	}
	link := func(url, label string) {
		if url != "" && !seen["link "+url] {
			seen["link "+url] = true
			links = append(links, wire.Link{URL: url, Label: label})
		}
	}
	mrkdwn := func(text string) {
		for _, t := range token.FindAllStringSubmatch(text, -1) {
			target, label := t[1], t[2]
			switch {
			case strings.HasPrefix(target, "@"):
				mention(wire.MentionUser, target[1:], "")
			case strings.HasPrefix(target, "#"):
				mention(wire.MentionChannel, target[1:], label)
			case strings.HasPrefix(target, "!subteam^"):
				mention(wire.MentionUsergroup, strings.TrimPrefix(target, "!subteam^"), strings.TrimPrefix(label, "@"))
			case target == "!here" || target == "!channel" || target == "!everyone":
				mention(wire.MentionBroadcast, target[1:], "")
			case strings.Contains(target, "://") || strings.HasPrefix(target, "mailto:"):
				link(target, label)
			}
		}
	}
	mrkdwn(text)
	var walk func(v any)
	walk = func(v any) {
		switch x := v.(type) {
		case []any:
			for _, e := range x {
				walk(e)
			}
		case map[string]any:
			str := func(k string) string { s, _ := x[k].(string); return s }
			switch str("type") {
			case "user":
				mention(wire.MentionUser, str("user_id"), "")
			case "channel":
				mention(wire.MentionChannel, str("channel_id"), "")
			case "usergroup":
				mention(wire.MentionUsergroup, str("usergroup_id"), "")
			case "broadcast":
				mention(wire.MentionBroadcast, str("range"), "")
			case "link":
				link(str("url"), str("text"))
			case "mrkdwn":
				mrkdwn(str("text"))
			}
			for _, k := range slices.Sorted(maps.Keys(x)) {
				walk(x[k])
			}
		}
	}
	if len(blocks) > 0 {
		var v any
		if json.Unmarshal(blocks, &v) == nil {
			walk(v)
		}
	}
	return mentions, links
}

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
