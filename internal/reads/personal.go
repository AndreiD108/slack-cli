package reads

import (
	"context"
	"strconv"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// savedStates maps wire states to Slack's.
var savedStates = map[string]string{
	wire.SavedOpen: "in_progress", wire.SavedCompleted: "completed", wire.SavedArchived: "archived",
}

// Saved answers `saved list`: the Later list newest first, reminders
// included.
func (r *Reader) Saved(ctx context.Context, s Scope, q wire.SavedQuery) (wire.SavedList, error) {
	f := userstate.SavedFilter{}
	if q.Conversation != "" {
		c, err := r.OneConversation(ctx, s, q.Conversation)
		if err != nil {
			return wire.SavedList{}, err
		}
		f.Conversation = c.ID
	}
	return r.savedPage(ctx, s, q, wire.CommandSavedList, f)
}

// Reminders answers `reminders list`: Later items with a due time, newest
// first.
func (r *Reader) Reminders(ctx context.Context, s Scope, q wire.SavedQuery) (wire.SavedList, error) {
	return r.savedPage(ctx, s, q, wire.CommandRemindersList, userstate.SavedFilter{DueOnly: true})
}

func (r *Reader) savedPage(ctx context.Context, s Scope, q wire.SavedQuery, command string, f userstate.SavedFilter) (wire.SavedList, error) {
	scope := f.Conversation
	cur, err := cursor(q.Cursor, command, scope)
	if err != nil {
		return wire.SavedList{}, err
	}
	if cur.ID != "" {
		k := strings.SplitN(cur.ID, "|", 3)
		created, err := strconv.ParseInt(cur.After, 10, 64)
		if len(k) != 3 || err != nil {
			_, err = wire.DecodeCursor("", command, scope)
			return wire.SavedList{}, err
		}
		f.After, f.AfterCreated = &userstate.SavedKey{ItemType: k[0], ItemID: k[1], TS: k[2]}, created
	}
	for _, st := range q.States {
		f.States = append(f.States, savedStates[st])
	}
	f.Limit = q.Limit + 1
	rows, err := userstate.SavedItems(r.Store, ctx, s.TeamID, f)
	if err != nil {
		return wire.SavedList{}, err
	}
	rows, more := page(rows, q.Limit)
	out := wire.SavedList{Items: make([]wire.SavedItem, len(rows))}
	for i := range rows {
		out.Items[i] = SavedRecord(s, rows[i])
	}
	if more {
		last := rows[len(rows)-1]
		out.NextCursor = wire.Cursor{
			Command: command, Scope: scope, After: strconv.FormatInt(last.DateCreated, 10),
			ID: last.ItemType + "|" + last.ItemID + "|" + last.TS, Dir: wire.CursorNext,
		}.Encode()
	}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeSaved))
	return out, err
}

// SavedRecord maps a Later item to its wire record.
func SavedRecord(s Scope, it userstate.SavedItem) wire.SavedItem {
	out := wire.SavedItem{Type: it.ItemType, State: wire.SavedOpen, Text: it.Text}
	for w, slack := range savedStates {
		if slack == it.State {
			out.State = w
		}
	}
	if it.ItemType == userstate.SavedMessage {
		out.Conversation, out.TS = it.ItemID, it.TS
		out.Permalink = permalink(s, store.Message{Conversation: it.ItemID, TS: it.TS})
	} else {
		out.ID = it.ItemID
	}
	out.CreatedAt, out.DueAt, out.DoneAt = unix(it.DateCreated), unix(it.DateDue), unix(it.DateCompleted)
	return out
}

// Sections answers `sections list`: the sidebar in order.
func (r *Reader) Sections(ctx context.Context, s Scope) (wire.SectionList, error) {
	rows, err := userstate.Sections(r.Store, ctx, s.TeamID)
	if err != nil {
		return wire.SectionList{}, err
	}
	out := wire.SectionList{Items: make([]wire.Section, len(rows))}
	for i := range rows {
		out.Items[i] = SectionRecord(rows[i])
	}
	out.Freshness, err = r.Present(ctx, s, s.directory(wire.ScopeSections))
	return out, err
}

// SectionRecord maps a section row to its wire record.
func SectionRecord(sec userstate.Section) wire.Section {
	out := wire.Section{
		ID: sec.ID, Name: sec.Name, Type: sec.Type, Emoji: sec.Emoji, Conversations: sec.Channels,
		ConversationsTruncated: sec.Truncated,
	}
	if out.Conversations == nil {
		out.Conversations = []string{}
	}
	return out
}

// lastRead reads the login's marker in a conversation or thread; "" when
// the archive has none.
func (r *Reader) lastRead(ctx context.Context, s Scope, conversation, threadTS string) (string, error) {
	m, _, err := userstate.GetReadMarker(r.Store, ctx, s.TeamID, conversation, threadTS)
	return m.LastRead, err
}
