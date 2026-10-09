package reads

import (
	"context"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/store"
)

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

// record builds one message's wire record from the stored columns; a deleted
// message keeps no content.
func record(s Scope, m store.Message, reactions []store.Reaction, files []store.File, full bool) wire.Message {
	rec := wire.Message{
		Conversation: m.Conversation, TS: m.TS, ThreadTS: m.ThreadTS, ReplyCount: m.ReplyCount,
		LatestReply: m.LatestReply, Author: wire.MemberRef{ID: m.User, Name: m.BotName},
		Subtype: m.Subtype, Text: m.Text, Deleted: m.Deleted, EditedTS: m.EditedTS,
		Attachments: normalize.DecodeAttachments(m.Attachments), Permalink: permalink(s, m),
	}
	rec.Mentions, rec.Links = normalize.References(m.Text)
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

func firstOf(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
