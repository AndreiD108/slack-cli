package sync

import (
	"encoding/json"
	"fmt"
	"strconv"
	"time"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// conversation maps a conversations.list object. Slack lists IMs and MPIMs
// only for their members and omits is_member on IMs, so both are joined.
func conversation(c *slackapi.Conversation) store.Conversation {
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

func user(u *slackapi.User) store.User {
	return store.User{
		ID: u.ID, Name: u.Name, RealName: firstNonEmpty(u.RealName, u.Profile.RealName),
		DisplayName: u.Profile.DisplayName, Deleted: u.Deleted, Bot: u.IsBot, Raw: u.Raw,
	}
}

// parts are the message fields slackapi.Message leaves in Raw.
type parts struct {
	Blocks    json.RawMessage `json:"blocks"`
	Files     json.RawMessage `json:"files"`
	Reactions []struct {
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

// writeMessage stores one history or replies message with its reactions and
// file metadata.
func writeMessage(tx *store.TeamTx, conversation string, m *slackapi.Message) error {
	var p parts
	if err := json.Unmarshal(m.Raw, &p); err != nil {
		return fmt.Errorf("decode message %s/%s: %w", conversation, m.TS, err)
	}
	row := store.Message{
		Conversation: conversation, TS: m.TS, ThreadTS: m.ThreadTS, User: firstNonEmpty(m.User, m.BotID),
		Subtype: m.Subtype, Text: m.Text, Blocks: p.Blocks, Files: p.Files, ReplyCount: m.ReplyCount,
		LatestReply: m.LatestReply, Raw: m.Raw,
	}
	if m.Edited != nil {
		row.EditedTS = m.Edited.TS
	}
	var reactions []store.Reaction
	for _, r := range p.Reactions {
		for _, u := range r.Users {
			reactions = append(reactions, store.Reaction{Name: r.Name, User: u})
		}
	}
	var files []fileMeta
	if len(p.Files) > 0 {
		if err := json.Unmarshal(p.Files, &files); err != nil {
			return fmt.Errorf("decode files of %s/%s: %w", conversation, m.TS, err)
		}
	}
	meta := make([]store.File, 0, len(files))
	for _, f := range files {
		if f.ID == "" {
			continue
		}
		meta = append(meta, store.File{
			ID: f.ID, Name: f.Name, Title: f.Title, Mimetype: f.Mimetype,
			Size: f.Size, URLPrivate: f.URLPrivate, Permalink: f.Permalink,
		})
	}
	_, err := tx.WriteMessage(row, reactions, meta)
	return err
}

// slackTS is t as a Slack timestamp at second precision.
func slackTS(t time.Time) string { return fmt.Sprintf("%010d.000000", t.Unix()) }

// tsSeconds is the whole-second part of a Slack timestamp; 0 when malformed.
func tsSeconds(ts string) int64 {
	whole := ts
	for i := range len(ts) {
		if ts[i] == '.' {
			whole = ts[:i]
			break
		}
	}
	n, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0
	}
	return n
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
