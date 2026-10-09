package apply

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Message event kinds. Slack sends all four as type message; the subtype
// names the last three.
const (
	KindMessage        = "message"
	KindMessageChanged = "message_changed"
	KindMessageDeleted = "message_deleted"
	KindMessageReplied = "message_replied"
)

// eventOnly are keys an event adds to a message that history replies lack;
// stripping them keeps a later history page of the same message a no-op.
var eventOnly = []string{"channel", "event_ts", "channel_type", "suppress_notification", "hidden"}

// newMessage stores a new message or thread reply. A reply stored for the
// first time moves its stored parent's reply count and latest reply; a new message in a joined
// conversation advances the conversation's live checkpoint.
func newMessage(env Env, ev Event) (Result, error) {
	var head struct {
		Channel string `json:"channel"`
	}
	if err := json.Unmarshal(ev.Raw, &head); err != nil {
		return Result{}, fmt.Errorf("decode message event: %w", err)
	}
	conv, ok, err := known(env, head.Channel)
	if err != nil || !ok {
		return Result{Unknown: head.Channel}, err
	}
	raw, err := strip(ev.Raw)
	if err != nil {
		return Result{}, err
	}
	var m slackapi.Message
	if err := json.Unmarshal(raw, &m); err != nil {
		return Result{}, fmt.Errorf("decode message event: %w", err)
	}
	_, err = env.Tx.Message(conv.ID, m.TS)
	isNew := errors.Is(err, store.ErrNotFound)
	if err != nil && !isNew {
		return Result{}, err
	}
	changed, err := WriteMessage(env.Tx, conv.ID, &m)
	if err != nil || !changed {
		return Result{}, err
	}
	thread := ""
	if m.ThreadTS != "" && m.ThreadTS != m.TS {
		thread = m.ThreadTS
		if isNew {
			if _, err := env.Tx.NoteReply(conv.ID, m.ThreadTS, m.TS); err != nil {
				return Result{}, err
			}
		}
	}
	if isNew && conv.Joined {
		if err := advanceLive(env.Tx, conv.ID, m.TS); err != nil {
			return Result{}, err
		}
	}
	return events(published(KindMessage, conv.ID, thread, m.TS, ev.Raw)), nil
}

// changedMessage applies an edit. An edit of a message the store does not
// hold opens a gap instead of creating the row; an older edit than the
// stored one changes nothing.
func changedMessage(env Env, ev Event) (Result, error) {
	var e struct {
		Channel string           `json:"channel"`
		Message slackapi.Message `json:"message"`
	}
	if err := json.Unmarshal(ev.Raw, &e); err != nil {
		return Result{}, fmt.Errorf("decode message_changed event: %w", err)
	}
	m := &e.Message
	stored, res, ok, err := target(env, e.Channel, m.TS)
	if err != nil || !ok {
		return res, err
	}
	r, err := messageRow(e.Channel, m)
	if err != nil {
		return Result{}, err
	}
	var changed bool
	if r.HasReactions {
		changed, err = env.Tx.WriteMessage(r.Message, r.Reactions, r.Files)
	} else {
		changed, err = env.Tx.EditMessage(r.Message, r.Files)
	}
	if err != nil || !changed {
		return Result{}, err
	}
	return events(published(KindMessageChanged, e.Channel, thread(&stored), m.TS, ev.Raw)), nil
}

// deletedMessage turns a stored message into a tombstone and lowers a
// deleted reply's parent; a delete of a message the store does not hold
// opens a gap.
func deletedMessage(env Env, ev Event) (Result, error) {
	var e struct {
		Channel   string `json:"channel"`
		DeletedTS string `json:"deleted_ts"`
	}
	if err := json.Unmarshal(ev.Raw, &e); err != nil {
		return Result{}, fmt.Errorf("decode message_deleted event: %w", err)
	}
	stored, res, ok, err := target(env, e.Channel, e.DeletedTS)
	if err != nil || !ok {
		return res, err
	}
	changed, err := env.Tx.DeleteMessage(e.Channel, e.DeletedTS, stored.ThreadTS)
	if err != nil || !changed {
		return Result{}, err
	}
	if parent := thread(&stored); parent != "" {
		if _, err := env.Tx.DropReply(e.Channel, parent); err != nil {
			return Result{}, err
		}
	}
	return events(published(KindMessageDeleted, e.Channel, thread(&stored), e.DeletedTS, ev.Raw)), nil
}

// repliedMessage applies Slack's new reply count and latest reply to a
// stored thread parent.
func repliedMessage(env Env, ev Event) (Result, error) {
	var e struct {
		Channel string           `json:"channel"`
		Message slackapi.Message `json:"message"`
	}
	if err := json.Unmarshal(ev.Raw, &e); err != nil {
		return Result{}, fmt.Errorf("decode message_replied event: %w", err)
	}
	parent := e.Message.ThreadTS
	if parent == "" {
		parent = e.Message.TS
	}
	_, res, ok, err := target(env, e.Channel, parent)
	if err != nil || !ok {
		return res, err
	}
	changed, err := env.Tx.SetThreadState(e.Channel, parent, e.Message.ReplyCount, e.Message.LatestReply)
	if err != nil || !changed {
		return Result{}, err
	}
	return events(published(KindMessageReplied, e.Channel, parent, parent, ev.Raw)), nil
}

// target reads the stored message an event changes. ok is false when there
// is nothing to change: the conversation is unknown (res names it), the
// message is a tombstone, or it is not stored and a gap was opened.
func target(env Env, conversation, ts string) (m store.Message, res Result, ok bool, err error) {
	if _, ok, err := known(env, conversation); err != nil || !ok {
		return m, Result{Unknown: conversation}, false, err
	}
	m, err = env.Tx.Message(conversation, ts)
	if errors.Is(err, store.ErrNotFound) {
		return m, Result{}, false, openGap(env, conversation, ts)
	}
	if err != nil {
		return m, Result{}, false, err
	}
	return m, Result{}, !m.Deleted, nil
}

// thread is the parent ts of a reply; "" for a top-level message or parent.
func thread(m *store.Message) string {
	if m.ThreadTS == m.TS {
		return ""
	}
	return m.ThreadTS
}

// strip removes the event-only keys from a message event.
func strip(raw json.RawMessage) (json.RawMessage, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil, fmt.Errorf("decode message event: %w", err)
	}
	for _, k := range eventOnly {
		delete(obj, k)
	}
	return json.Marshal(obj)
}

func advanceLive(tx *store.TeamTx, conversation, ts string) error {
	cur, _, err := tx.Checkpoint(conversation, store.LiveCheckpoint)
	if err != nil || store.CompareTS(ts, cur) <= 0 {
		return err
	}
	return tx.SetCheckpoint(conversation, store.LiveCheckpoint, ts)
}
