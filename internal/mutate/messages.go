package mutate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/attach"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// messageTarget is the attempt target of message writes.
type messageTarget struct {
	Conversation string       `json:"conversation"`
	TS           string       `json:"ts,omitempty"`
	ThreadTS     string       `json:"thread_ts,omitempty"`
	Name         string       `json:"name,omitempty"`
	Files        []targetFile `json:"files,omitempty"`
}

var slackTS = regexp.MustCompile(`^\d{10}\.\d{6}$`)

func checkTS(flag, ts string) error {
	if slackTS.MatchString(ts) {
		return nil
	}
	return failure.New(failure.Usage, fmt.Sprintf("%s %q is not a Slack ts", flag, ts),
		"pass the ts field of a message from `slack-cli messages history` or `threads replies`, e.g. 1712345678.123456")
}

func checkContent(text string, blocks json.RawMessage) error {
	if strings.TrimSpace(text) == "" && len(blocks) == 0 {
		return failure.New(failure.Usage, "the message has no content", "pass --text, --blocks, or both")
	}
	return nil
}

func checkSendContent(req wire.MessageSendRequest) error {
	if len(req.Files) > 0 {
		return nil
	}
	if strings.TrimSpace(req.Text) == "" && len(req.Blocks) == 0 {
		return failure.New(failure.Usage, "the message has no content", "pass --text, --blocks, --file, or a combination")
	}
	return nil
}

// Send posts a message, or a thread reply when req.ThreadTS is set. With
// files, it uploads them and shares them in one message captioned by the
// text.
func (m *Mutator) Send(ctx context.Context, l Login, req wire.MessageSendRequest) (any, error) {
	if err := checkSendContent(req); err != nil {
		return nil, err
	}
	name := wire.OpMessageSend
	if req.ThreadTS != "" {
		if err := checkTS("thread_ts", req.ThreadTS); err != nil {
			return nil, err
		}
		name = wire.OpMessageReply
	} else if req.Broadcast {
		return nil, failure.New(failure.Usage, "--broadcast applies only to thread replies", "use `slack-cli messages reply` with --broadcast")
	}
	files, err := m.prepareFiles(ctx, req)
	if err != nil {
		return nil, err
	}
	conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
	if err != nil {
		return nil, err
	}
	verify := fmt.Sprintf("wait a few seconds for the live feed, then look for the text in `slack-cli messages history %s`", conv.ID)
	if req.ThreadTS != "" {
		verify = fmt.Sprintf("wait a few seconds for the live feed, then look for the text in `slack-cli threads replies %s %s`", conv.ID, req.ThreadTS)
	}
	var ts string
	var ids []string
	var completed []slackapi.FileObject
	return m.run(ctx, l, req.AttemptID, operation{
		name:      name,
		target:    messageTarget{Conversation: conv.ID, ThreadTS: req.ThreadTS, Files: targetFiles(files)},
		verify:    verify,
		allowance: allowanceFor(files),
		send: func(ctx context.Context) (any, error) {
			if len(files) > 0 {
				if !checked(files) {
					return nil, errUnchecked
				}
				var err error
				ids, completed, err = attach.Share(ctx, l.Slack, files, attach.Destination{Channel: conv.ID, ThreadTS: req.ThreadTS, Comment: req.Text})
				return okSummary(map[string]any{"channel": conv.ID, "files": ids}), err
			}
			posted, err := l.Slack.PostMessage(ctx, slackapi.PostParams{
				Channel: conv.ID, Text: req.Text, Blocks: req.Blocks, ThreadTS: req.ThreadTS, Broadcast: req.Broadcast,
			})
			ts = posted.TS
			return okSummary(map[string]any{"channel": posted.Channel, "ts": posted.TS}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			if len(files) > 0 && ts == "" {
				var err error
				if ts, err = m.sharedTS(ctx, l.Slack, conv.ID, ids, completed); err != nil {
					return nil, nil, err
				}
			}
			msg, found, err := locate(ctx, l.Slack, conv.ID, ts, req.ThreadTS, true)
			if err != nil {
				return nil, nil, err
			}
			if err := sameMessage(msg, found, l.UserID, req.Text); err != nil {
				return nil, nil, err
			}
			if err := hasFiles(msg, ids); err != nil {
				return nil, nil, err
			}
			reply := wire.MessageWritten{AttemptID: req.AttemptID, Conversation: conv.ID, TS: msg.TS, ThreadTS: req.ThreadTS, Broadcast: req.Broadcast, Files: ids}
			ev, err := messageEvent(conv.ID, msg)
			return reply, []apply.Event{ev}, err
		},
	})
}

// Edit replaces a message's text and blocks.
func (m *Mutator) Edit(ctx context.Context, l Login, req wire.MessageEditRequest) (any, error) {
	if err := checkContent(req.Text, req.Blocks); err != nil {
		return nil, err
	}
	if err := checkTS("ts", req.TS); err != nil {
		return nil, err
	}
	conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
	if err != nil {
		return nil, err
	}
	thread, known := m.threadOf(ctx, l, conv.ID, req.TS)
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpMessageEdit,
		target: messageTarget{Conversation: conv.ID, TS: req.TS},
		verify: fmt.Sprintf("wait a few seconds for the live feed, then compare the text in `slack-cli messages get %s %s`", conv.ID, req.TS),
		send: func(ctx context.Context) (any, error) {
			p, err := l.Slack.UpdateMessage(ctx, req.TS, slackapi.PostParams{Channel: conv.ID, Text: req.Text, Blocks: req.Blocks})
			return okSummary(map[string]any{"channel": p.Channel, "ts": p.TS}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			msg, found, err := locate(ctx, l.Slack, conv.ID, req.TS, thread, known)
			if err != nil {
				return nil, nil, err
			}
			if err := sameMessage(msg, found, l.UserID, req.Text); err != nil {
				return nil, nil, err
			}
			reply := wire.MessageWritten{AttemptID: req.AttemptID, Conversation: conv.ID, TS: msg.TS, ThreadTS: replyThread(msg)}
			if msg.Edited != nil {
				reply.EditedTS = msg.Edited.TS
			}
			ev, err := slackEvent(map[string]any{"type": "message", "subtype": apply.KindMessageChanged, "channel": conv.ID, "message": msg.Raw})
			return reply, []apply.Event{{Kind: apply.KindMessageChanged, Raw: ev}}, err
		},
	})
}

// Delete deletes a message or reply.
func (m *Mutator) Delete(ctx context.Context, l Login, req wire.MessageTarget) (any, error) {
	if err := checkTS("ts", req.TS); err != nil {
		return nil, err
	}
	conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
	if err != nil {
		return nil, err
	}
	thread, known := m.threadOf(ctx, l, conv.ID, req.TS)
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpMessageDelete,
		target: messageTarget{Conversation: conv.ID, TS: req.TS},
		verify: fmt.Sprintf("wait a few seconds for the live feed, then check that `slack-cli messages get %s %s` shows deleted true", conv.ID, req.TS),
		send: func(ctx context.Context) (any, error) {
			return okSummary(nil), l.Slack.DeleteMessage(ctx, conv.ID, req.TS)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			msg, found, err := locate(ctx, l.Slack, conv.ID, req.TS, thread, known)
			if err != nil {
				return nil, nil, err
			}
			if found && msg.Subtype != "tombstone" {
				return nil, nil, &mismatch{message: "the message is still in Slack", observed: map[string]any{"ts": msg.TS, "text": msg.Text}}
			}
			ev, err := slackEvent(map[string]any{"type": "message", "subtype": apply.KindMessageDeleted, "channel": conv.ID, "deleted_ts": req.TS})
			return wire.MessageDeleted{AttemptID: req.AttemptID, Conversation: conv.ID, TS: req.TS},
				[]apply.Event{{Kind: apply.KindMessageDeleted, Raw: ev}}, err
		},
	})
}

// threadOf returns the stored thread parent of a message ("" when top
// level); known is false when the store does not hold the message.
func (m *Mutator) threadOf(ctx context.Context, l Login, conversation, ts string) (string, bool) {
	msg, err := m.Store.Message(ctx, l.Scope.TeamID, conversation, ts)
	if err != nil {
		return "", false
	}
	if msg.ThreadTS == msg.TS {
		return "", true
	}
	return msg.ThreadTS, true
}

// locate reads one message from Slack. thread is its parent ("" for a
// top-level message); when known is false the message may be either, so a
// miss in history is looked up as a thread reply too.
func locate(ctx context.Context, c *slackapi.Client, channel, ts, thread string, known bool) (slackapi.Message, bool, error) {
	if thread == "" {
		page, err := c.History(ctx, slackapi.HistoryParams{Channel: channel, Oldest: ts, Latest: ts, Inclusive: true, Limit: 1})
		if err != nil {
			return slackapi.Message{}, false, err
		}
		if msg, ok := find(page.Messages, ts); ok || known {
			return msg, ok, nil
		}
		thread = ts
	}
	page, err := c.Replies(ctx, slackapi.HistoryParams{Channel: channel, TS: thread, Oldest: ts, Latest: ts, Inclusive: true})
	if se, ok := errors.AsType[*slackapi.SlackError](err); ok && se.Code == "thread_not_found" {
		return slackapi.Message{}, false, nil
	}
	if err != nil {
		return slackapi.Message{}, false, err
	}
	msg, ok := find(page.Messages, ts)
	return msg, ok, nil
}

func find(msgs []slackapi.Message, ts string) (slackapi.Message, bool) {
	for _, m := range msgs {
		if m.TS == ts {
			return m, true
		}
	}
	return slackapi.Message{}, false
}

// sameMessage checks a message read back after a post or edit.
func sameMessage(msg slackapi.Message, found bool, self, text string) error {
	if !found || msg.Subtype == "tombstone" {
		return &mismatch{message: "the message is not in Slack", observed: map[string]any{"found": false}}
	}
	if msg.User != self {
		return &mismatch{message: "the message at this ts has another author", observed: map[string]any{"ts": msg.TS, "user": msg.User}}
	}
	if strings.TrimSpace(text) != "" && normalText(msg.Text) != normalText(text) {
		return &mismatch{message: "Slack holds different text", observed: map[string]any{"ts": msg.TS, "text": msg.Text}}
	}
	return nil
}

var linkMarkup = regexp.MustCompile(`<((?:https?|mailto):[^|>]+)(?:\|[^>]*)?>`)

var entities = strings.NewReplacer("&amp;", "&", "&lt;", "<", "&gt;", ">")

// normalText undoes what Slack does to posted text: escaping &, <, > and
// wrapping links in <...>.
func normalText(s string) string {
	return strings.TrimSpace(entities.Replace(linkMarkup.ReplaceAllString(s, "$1")))
}

func replyThread(msg slackapi.Message) string {
	if msg.ThreadTS == msg.TS {
		return ""
	}
	return msg.ThreadTS
}

// messageEvent is the message event Slack sends for a new message.
func messageEvent(channel string, msg slackapi.Message) (apply.Event, error) {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(msg.Raw, &obj); err != nil {
		return apply.Event{}, fmt.Errorf("decode posted message: %w", err)
	}
	obj["channel"], _ = json.Marshal(channel)
	raw, err := json.Marshal(obj)
	return apply.Event{Kind: apply.KindMessage, Raw: raw}, err
}

func slackEvent(v map[string]any) (json.RawMessage, error) { return json.Marshal(v) }

func okSummary(extra map[string]any) map[string]any {
	out := map[string]any{"ok": true}
	for k, v := range extra {
		if v != "" {
			out[k] = v
		}
	}
	return out
}
