package mutate

import (
	"context"
	"fmt"
	"strconv"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// markKinds are the read-marker event kinds per conversation kind.
var markKinds = map[store.Kind]string{
	store.KindChannel: personal.KindChannelMarked, store.KindPrivate: personal.KindGroupMarked,
	store.KindDM: personal.KindIMMarked, store.KindGroupDM: personal.KindMPIMMarked,
}

// Mark moves the login's read marker in a conversation, or in a thread when
// req.ThreadTS is set. read marks everything through req.TS (default the
// newest stored message) read; otherwise req.TS and everything after it
// become unread, as Slack's client does it: the marker moves to just before
// req.TS.
func (m *Mutator) Mark(ctx context.Context, l Login, req wire.ReadMarkRequest, read bool) (any, error) {
	conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
	if err != nil {
		return nil, err
	}
	if req.ThreadTS != "" {
		if err := checkTS("thread_ts", req.ThreadTS); err != nil {
			return nil, err
		}
	}
	op := wire.OpReadMark
	if !read {
		op = wire.OpReadUnmark
	}
	// The stored target keeps the ts as given, so a replay of a default mark
	// is not refused once newer messages arrived.
	target := messageTarget{Conversation: conv.ID, ThreadTS: req.ThreadTS, TS: req.TS}
	ts := req.TS
	switch {
	case ts != "":
		if err := checkTS("ts", ts); err != nil {
			return nil, err
		}
	case !read:
		return nil, failure.New(failure.Usage, "unmark needs the first unread message",
			"pass --ts with the ts of the first message that should be unread")
	default:
		if ts, err = m.Store.NewestTS(ctx, l.Scope.TeamID, conv.ID, req.ThreadTS); err != nil {
			return nil, err
		}
		if ts == "" {
			return nil, failure.New(failure.NotFound, fmt.Sprintf("the archive holds no message of %s yet", conv.ID),
				"pass --ts, or wait for sync to read the conversation: `slack-cli sync status`")
		}
	}
	want := ts
	if !read {
		want = beforeTS(ts)
	}
	where := conv.ID
	if req.ThreadTS != "" {
		where += " thread " + req.ThreadTS
	}
	return m.run(ctx, l, req.AttemptID, operation{
		name:   op,
		target: target,
		verify: "check last_read in `slack-cli conversations get " + conv.ID + "`" + threadVerify(conv.ID, req.ThreadTS),
		send: func(ctx context.Context) (any, error) {
			if req.ThreadTS != "" {
				return okSummary(nil), l.Slack.MarkThread(ctx, conv.ID, req.ThreadTS, ts, read)
			}
			return okSummary(nil), l.Slack.MarkConversation(ctx, conv.ID, want)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			got, err := m.lastReadOnSlack(ctx, l, conv.ID, req.ThreadTS)
			if err != nil {
				return nil, nil, err
			}
			if got != want {
				return nil, nil, &mismatch{
					message:  fmt.Sprintf("Slack's read marker in %s is %q", where, got),
					observed: map[string]any{"last_read": got},
				}
			}
			reply := wire.ReadMarked{AttemptID: req.AttemptID, Conversation: conv.ID, ThreadTS: req.ThreadTS, LastRead: want}
			ev := map[string]any{"type": markKinds[conv.Kind], "channel": conv.ID, "ts": want}
			if req.ThreadTS != "" {
				ev = map[string]any{"type": personal.KindThreadMarked, "subscription": map[string]any{
					"channel": conv.ID, "thread_ts": req.ThreadTS, "last_read": want,
				}}
			}
			raw, err := slackEvent(ev)
			return reply, []apply.Event{{Kind: ev["type"].(string), Raw: raw}}, err
		},
	})
}

func threadVerify(conversation, threadTS string) string {
	if threadTS == "" {
		return ""
	}
	return fmt.Sprintf(" or `slack-cli threads replies %s %s`", conversation, threadTS)
}

// lastReadOnSlack reads the login's marker from Slack: client.counts for a
// conversation, the thread parent for a thread. "" when Slack lists none.
func (m *Mutator) lastReadOnSlack(ctx context.Context, l Login, conversation, threadTS string) (string, error) {
	if threadTS != "" {
		tm, err := l.Slack.ThreadMarkOf(ctx, conversation, threadTS)
		return tm.LastRead, err
	}
	counts, err := l.Slack.Counts(ctx)
	if err != nil {
		return "", err
	}
	for _, list := range [][]slackapi.ConversationCount{counts.Channels, counts.MPIMs, counts.IMs} {
		for _, c := range list {
			if c.ID == conversation {
				return c.LastRead, nil
			}
		}
	}
	return "", nil
}

// beforeTS is the ts one microsecond before ts.
func beforeTS(ts string) string {
	sec, frac, _ := strings.Cut(ts, ".")
	s, err1 := strconv.ParseInt(sec, 10, 64)
	f, err2 := strconv.ParseInt(frac, 10, 64)
	if err1 != nil || err2 != nil || len(frac) != 6 {
		return ts
	}
	t := s*1_000_000 + f - 1
	return fmt.Sprintf("%0*d.%06d", len(sec), t/1_000_000, t%1_000_000)
}
