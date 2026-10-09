package apply

import (
	"encoding/json"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Conversation maps a Slack conversation object. Slack lists IMs and MPIMs
// only for their members and omits is_member on IMs, so both are joined.
func Conversation(c *slackapi.Conversation) store.Conversation {
	kind := store.KindChannel
	switch {
	case c.IsIM:
		kind = store.KindDM
	case c.IsMPIM:
		kind = store.KindGroupDM
	case c.IsPrivate || c.IsGroup:
		kind = store.KindPrivate
	}
	return store.Conversation{
		ID: c.ID, Kind: kind, Name: c.Name, Topic: c.Topic.Value, Purpose: c.Purpose.Value,
		DMUserID: c.User, Joined: c.IsMember || c.IsIM || c.IsMPIM, Archived: c.IsArchived,
		ExtShared: c.IsExtShared, Created: c.Created, Raw: c.Raw,
	}
}

// User maps a Slack user object.
func User(u *slackapi.User) store.User {
	return store.User{
		ID: u.ID, Name: u.Name, RealName: firstNonEmpty(u.RealName, u.Profile.RealName),
		DisplayName: u.Profile.DisplayName, Deleted: u.Deleted, Bot: u.IsBot, Raw: u.Raw,
	}
}

// parts are the message fields slackapi.Message leaves in Raw that
// normalize.Message does not cover.
type parts struct {
	Files     json.RawMessage `json:"files"`
	Reactions *[]struct {
		Name  string   `json:"name"`
		Users []string `json:"users"`
	} `json:"reactions"`
}

type fileMeta struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Title      string `json:"title"`
	Mimetype   string `json:"mimetype"`
	Size       int64  `json:"size"`
	URLPrivate string `json:"url_private"`
	Permalink  string `json:"permalink"`
}

// row is a Slack message as store rows. HasReactions is false when Slack
// sent no reactions field, which an edit event may omit.
type row struct {
	Message      store.Message
	Reactions    []store.Reaction
	HasReactions bool
	Files        []store.File
}

func messageRow(conversation string, m *slackapi.Message) (row, error) {
	var p parts
	if err := json.Unmarshal(m.Raw, &p); err != nil {
		return row{}, fmt.Errorf("decode message %s/%s: %w", conversation, m.TS, err)
	}
	c := normalize.Message(m.Raw)
	r := row{Message: store.Message{
		Conversation: conversation, TS: m.TS, ThreadTS: m.ThreadTS, User: firstNonEmpty(m.User, m.BotID),
		Subtype: m.Subtype, Text: c.Text, BotName: c.BotName, Attachments: normalize.AttachmentsJSON(c.Attachments),
		Files: p.Files, ReplyCount: m.ReplyCount, LatestReply: m.LatestReply, BotPost: botPost(m, c.Attachments),
	}}
	if m.Edited != nil {
		r.Message.EditedTS = m.Edited.TS
	}
	if p.Reactions != nil {
		r.HasReactions = true
		for _, x := range *p.Reactions {
			for _, u := range x.Users {
				r.Reactions = append(r.Reactions, store.Reaction{Name: x.Name, User: u})
			}
		}
	}
	var files []fileMeta
	if len(p.Files) > 0 {
		if err := json.Unmarshal(p.Files, &files); err != nil {
			return row{}, fmt.Errorf("decode files of %s/%s: %w", conversation, m.TS, err)
		}
	}
	for _, f := range files {
		if f.ID == "" {
			continue
		}
		r.Files = append(r.Files, store.File{
			ID: f.ID, Name: f.Name, Title: f.Title, Mimetype: f.Mimetype,
			Size: f.Size, URLPrivate: f.URLPrivate, Permalink: f.Permalink,
		})
	}
	return r, nil
}

// botPost reports whether m is a bot's message carrying no quote, link, or
// app attachment: the messages the monitoring rule counts.
func botPost(m *slackapi.Message, attachments []wire.Attachment) bool {
	if m.BotID == "" && m.Subtype != "bot_message" {
		return false
	}
	for _, a := range attachments {
		if a.Kind != wire.AttachmentCard {
			return false
		}
	}
	return true
}

// WriteMessage stores one Slack message with its reactions and file
// metadata, and reports whether the row changed.
func WriteMessage(tx *store.TeamTx, conversation string, m *slackapi.Message) (bool, error) {
	r, err := messageRow(conversation, m)
	if err != nil {
		return false, err
	}
	return tx.WriteMessage(r.Message, r.Reactions, r.Files)
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
