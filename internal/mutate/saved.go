package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// savedTarget is the stored target of a Later write.
type savedTarget struct {
	Type string `json:"type"`
	ID   string `json:"id,omitempty"`
	TS   string `json:"ts,omitempty"`
	Due  int64  `json:"due_unix,omitempty"`
	Text string `json:"text,omitempty"`
}

// openFilter is the saved.list filter of open items.
const openFilter = "saved"

// SavedAdd saves a message to Later, with a reminder when req.DueUnix is set.
func (m *Mutator) SavedAdd(ctx context.Context, l Login, req wire.SavedAddRequest) (any, error) {
	ref, err := m.savedMessage(ctx, l, req.Conversation, req.TS)
	if err != nil {
		return nil, err
	}
	return m.addSaved(ctx, l, req.AttemptID, wire.OpSavedAdd, ref, req.DueUnix)
}

// SavedComplete marks a saved message completed.
func (m *Mutator) SavedComplete(ctx context.Context, l Login, req wire.SavedTarget) (any, error) {
	ref, err := m.savedMessage(ctx, l, req.Conversation, req.TS)
	if err != nil {
		return nil, err
	}
	return m.completeSaved(ctx, l, req.AttemptID, wire.OpSavedComplete, ref)
}

// SavedRemove takes a message out of Later.
func (m *Mutator) SavedRemove(ctx context.Context, l Login, req wire.SavedTarget) (any, error) {
	ref, err := m.savedMessage(ctx, l, req.Conversation, req.TS)
	if err != nil {
		return nil, err
	}
	return m.removeSaved(ctx, l, req.AttemptID, wire.OpSavedRemove, ref)
}

// ReminderAdd sets a reminder: on a message, which saves it with a due
// time, or with text alone, which Slack files in Later as a reminder item.
func (m *Mutator) ReminderAdd(ctx context.Context, l Login, req wire.ReminderAddRequest) (any, error) {
	if req.AtUnix <= 0 {
		return nil, failure.New(failure.Usage, "the reminder has no time", "pass --at as RFC 3339 or Unix seconds")
	}
	if req.Conversation != "" || req.TS != "" {
		if strings.TrimSpace(req.Text) != "" {
			return nil, failure.New(failure.Usage, "a reminder on a message takes no text",
				"pass --text alone for a text reminder, or --conversation and --ts for a message reminder")
		}
		ref, err := m.savedMessage(ctx, l, req.Conversation, req.TS)
		if err != nil {
			return nil, err
		}
		return m.addSaved(ctx, l, req.AttemptID, wire.OpReminderAdd, ref, req.AtUnix)
	}
	text := strings.TrimSpace(req.Text)
	if text == "" {
		return nil, failure.New(failure.Usage, "the reminder has no text", "pass --text, or --conversation and --ts for a message reminder")
	}
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpReminderAdd,
		target: savedTarget{Type: userstate.SavedReminder, Due: req.AtUnix, Text: text},
		verify: "wait a few seconds for the live feed, then look for the reminder in `slack-cli reminders list`",
		send: func(ctx context.Context) (any, error) {
			r, err := l.Slack.AddReminder(ctx, text, req.AtUnix)
			return okSummary(map[string]any{"reminder": r.ID}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			it, ok, err := findReminder(ctx, l.Slack, text, req.AtUnix)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, &mismatch{
					message:  "no open reminder in Slack's Later list has this text and time",
					observed: map[string]any{"found": false},
				}
			}
			return savedWritten(l, req.AttemptID, it, personal.KindSavedAdded)
		},
	})
}

// ReminderComplete marks a reminder completed by its Later item id.
func (m *Mutator) ReminderComplete(ctx context.Context, l Login, req wire.ReminderTarget) (any, error) {
	ref, err := reminderRef(req.ID)
	if err != nil {
		return nil, err
	}
	return m.completeSaved(ctx, l, req.AttemptID, wire.OpReminderComplete, ref)
}

// ReminderDelete deletes a reminder by its Later item id.
func (m *Mutator) ReminderDelete(ctx context.Context, l Login, req wire.ReminderTarget) (any, error) {
	ref, err := reminderRef(req.ID)
	if err != nil {
		return nil, err
	}
	return m.removeSaved(ctx, l, req.AttemptID, wire.OpReminderDelete, ref)
}

func reminderRef(id string) (slackapi.SavedRef, error) {
	if strings.TrimSpace(id) == "" {
		return slackapi.SavedRef{}, failure.New(failure.Usage, "no reminder id", "pass the id field of a reminder from `slack-cli reminders list`")
	}
	return slackapi.SavedRef{Type: userstate.SavedReminder, ID: id}, nil
}

func (m *Mutator) savedMessage(ctx context.Context, l Login, conversation, ts string) (slackapi.SavedRef, error) {
	if err := checkTS("ts", ts); err != nil {
		return slackapi.SavedRef{}, err
	}
	c, err := m.Reads.OneConversation(ctx, l.Reads, conversation)
	if err != nil {
		return slackapi.SavedRef{}, err
	}
	return slackapi.SavedRef{Type: userstate.SavedMessage, ID: c.ID, TS: ts}, nil
}

func (m *Mutator) addSaved(ctx context.Context, l Login, id, op string, ref slackapi.SavedRef, due int64) (any, error) {
	if due < 0 {
		return nil, failure.New(failure.Usage, "the due time is before 1970", "pass the time as RFC 3339 or Unix seconds")
	}
	return m.run(ctx, l, id, operation{
		name:   op,
		target: savedTarget{Type: ref.Type, ID: ref.ID, TS: ref.TS, Due: due},
		verify: verifySaved(ref),
		send: func(ctx context.Context) (any, error) {
			_, err := l.Slack.SavedAdd(ctx, ref, due)
			return okSummary(nil), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			it, ok, err := findSaved(ctx, l.Slack, ref, openFilter)
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, &mismatch{message: "the item is not in Slack's open Later list", observed: map[string]any{"found": false}}
			}
			if due > 0 && it.DateDue != due {
				held := time.Unix(it.DateDue, 0).UTC().Format(time.RFC3339)
				return nil, nil, &mismatch{
					message:  "Slack holds due time " + held,
					observed: map[string]any{"due_at": held, "state": it.State},
				}
			}
			return savedWritten(l, id, it, personal.KindSavedAdded)
		},
	})
}

func (m *Mutator) completeSaved(ctx context.Context, l Login, id, op string, ref slackapi.SavedRef) (any, error) {
	return m.run(ctx, l, id, operation{
		name:   op,
		target: savedTarget{Type: ref.Type, ID: ref.ID, TS: ref.TS},
		verify: verifySaved(ref),
		send: func(ctx context.Context) (any, error) {
			_, err := l.Slack.SavedUpdate(ctx, ref, "completed", nil)
			return okSummary(nil), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			it, ok, err := findSaved(ctx, l.Slack, ref, "completed")
			if err != nil {
				return nil, nil, err
			}
			if !ok {
				return nil, nil, &mismatch{message: "the item is not in Slack's completed Later list", observed: map[string]any{"found": false}}
			}
			return savedWritten(l, id, it, personal.KindSavedUpdated)
		},
	})
}

// removeSaved deletes a Later item. saved.delete answers ok for an absent
// item, so the item is looked up first and a missing one is not_found.
func (m *Mutator) removeSaved(ctx context.Context, l Login, id, op string, ref slackapi.SavedRef) (any, error) {
	var updated int64
	return m.run(ctx, l, id, operation{
		name:   op,
		target: savedTarget{Type: ref.Type, ID: ref.ID, TS: ref.TS},
		verify: verifySaved(ref),
		send: func(ctx context.Context) (any, error) {
			it, ok, err := findSaved(ctx, l.Slack, ref)
			if err != nil {
				return nil, err
			}
			if !ok {
				return nil, failure.New(failure.NotFound, "Slack's Later list has no "+describeSaved(ref),
					"list the login's Later items with `slack-cli saved list` or `slack-cli reminders list`")
			}
			updated = it.DateUpdated
			return okSummary(nil), l.Slack.SavedDelete(ctx, ref)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			it, ok, err := findSaved(ctx, l.Slack, ref)
			if err != nil {
				return nil, nil, err
			}
			if ok {
				return nil, nil, &mismatch{message: "the item is still in Slack's Later list", observed: map[string]any{"state": it.State}}
			}
			reply := wire.SavedRemoved{AttemptID: id, Type: ref.Type}
			if ref.Type == userstate.SavedMessage {
				reply.Conversation, reply.TS = ref.ID, ref.TS
			} else {
				reply.ID = ref.ID
			}
			raw, err := slackEvent(map[string]any{"type": personal.KindSavedDeleted, "saved": map[string]any{
				"item_type": ref.Type, "item_id": ref.ID, "ts": ref.TS, "date_updated": updated,
			}})
			return reply, []apply.Event{{Kind: personal.KindSavedDeleted, Raw: raw}}, err
		},
	})
}

func savedWritten(l Login, id string, it slackapi.SavedItem, kind string) (any, []apply.Event, error) {
	reply := wire.SavedWritten{AttemptID: id, Item: reads.SavedRecord(l.Reads, personal.SavedItem(&it))}
	raw, err := slackEvent(map[string]any{"type": kind, "saved": json.RawMessage(it.Raw)})
	return reply, []apply.Event{{Kind: kind, Raw: raw}}, err
}

func describeSaved(ref slackapi.SavedRef) string {
	if ref.Type == userstate.SavedMessage {
		return fmt.Sprintf("message %s in %s", ref.TS, ref.ID)
	}
	return "reminder " + ref.ID
}

func verifySaved(ref slackapi.SavedRef) string {
	if ref.Type == userstate.SavedMessage {
		return "wait a few seconds for the live feed, then look for the message in `slack-cli saved list --conversation " + ref.ID + "`"
	}
	return "wait a few seconds for the live feed, then look for " + ref.ID + " in `slack-cli reminders list`"
}

// findSaved walks saved.list under filters (every filter when none) for
// ref. A reminder matches by id alone.
func findSaved(ctx context.Context, c *slackapi.Client, ref slackapi.SavedRef, filters ...string) (slackapi.SavedItem, bool, error) {
	var out slackapi.SavedItem
	found := false
	err := walkSaved(ctx, c, filters, func(it slackapi.SavedItem) bool {
		if it.ItemType == ref.Type && it.ItemID == ref.ID && (ref.Type != userstate.SavedMessage || it.TS == ref.TS) {
			out, found = it, true
		}
		return found
	})
	return out, found, err
}

// findReminder finds the newest open reminder item with text due at at.
func findReminder(ctx context.Context, c *slackapi.Client, text string, at int64) (slackapi.SavedItem, bool, error) {
	var out slackapi.SavedItem
	found := false
	err := walkSaved(ctx, c, []string{openFilter}, func(it slackapi.SavedItem) bool {
		if it.ItemType == userstate.SavedReminder && it.DateDue == at &&
			strings.TrimSpace(personal.SavedItem(&it).Text) == text && (!found || it.DateCreated > out.DateCreated) {
			out, found = it, true
		}
		return false
	})
	return out, found, err
}

// walkSaved pages saved.list under each filter until visit returns true.
func walkSaved(ctx context.Context, c *slackapi.Client, filters []string, visit func(slackapi.SavedItem) bool) error {
	if len(filters) == 0 {
		filters = slackapi.SavedFilters
	}
	for _, f := range filters {
		cursor := ""
		for {
			page, err := c.SavedList(ctx, f, cursor)
			if err != nil {
				return err
			}
			for _, it := range page.Items {
				if visit(it) {
					return nil
				}
			}
			next := page.ResponseMetadata.NextCursor
			if next == "" || next == cursor {
				break
			}
			cursor = next
		}
	}
	return nil
}
