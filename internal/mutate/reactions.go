package mutate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// React adds or removes the login's reaction on a message. Slack stores an
// alias under its canonical name (thumbsup becomes +1), so the check compares
// the login's reactions before and after the write instead of the name.
func (m *Mutator) React(ctx context.Context, l Login, req wire.ReactionRequest, add bool) (any, error) {
	name := strings.Trim(strings.TrimSpace(req.Name), ":")
	if name == "" || strings.ContainsAny(name, " :") {
		return nil, failure.New(failure.Usage, fmt.Sprintf("%q is not an emoji name", req.Name),
			"pass the name without colons, e.g. thumbsup or white_check_mark")
	}
	if err := checkTS("ts", req.TS); err != nil {
		return nil, err
	}
	conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
	if err != nil {
		return nil, err
	}
	op, kind, already := wire.OpReactionRemove, apply.KindReactionRemoved, "no_reaction"
	if add {
		op, kind, already = wire.OpReactionAdd, apply.KindReactionAdded, "already_reacted"
	}
	var before []string
	var unchanged bool
	return m.run(ctx, l, req.AttemptID, operation{
		name:   op,
		target: messageTarget{Conversation: conv.ID, TS: req.TS, Name: name},
		verify: fmt.Sprintf("wait a few seconds for the live feed, then check the reactions in `slack-cli messages get %s %s`", conv.ID, req.TS),
		send: func(ctx context.Context) (any, error) {
			rs, err := l.Slack.Reactions(ctx, conv.ID, req.TS)
			if err != nil {
				return nil, err
			}
			before = mine(rs, l.UserID)
			write := l.Slack.RemoveReaction
			if add {
				write = l.Slack.AddReaction
			}
			err = write(ctx, conv.ID, req.TS, name)
			if se, ok := errors.AsType[*slackapi.SlackError](err); ok && se.Code == already {
				unchanged = true
				return map[string]any{"ok": false, "error": se.Code}, nil
			}
			return okSummary(nil), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			rs, err := l.Slack.Reactions(ctx, conv.ID, req.TS)
			if err != nil {
				return nil, nil, err
			}
			after := mine(rs, l.UserID)
			stored, ok := reacted(name, before, after, add, unchanged)
			if !ok {
				state := "absent"
				if add {
					state = "present"
				}
				return nil, nil, &mismatch{
					message:  fmt.Sprintf("the login's %s reaction is not %s", name, state),
					observed: map[string]any{"own_reactions": after},
				}
			}
			reply := wire.ReactionWritten{AttemptID: req.AttemptID, Conversation: conv.ID, TS: req.TS, Name: stored, Unchanged: unchanged}
			if unchanged {
				return reply, nil, nil
			}
			ev, err := slackEvent(map[string]any{
				"type": kind, "user": l.UserID, "reaction": stored,
				"item": map[string]any{"type": "message", "channel": conv.ID, "ts": req.TS},
			})
			return reply, []apply.Event{{Kind: kind, Raw: ev}}, err
		},
	})
}

// mine lists the reaction names a member is among.
func mine(rs []slackapi.Reaction, member string) []string {
	var out []string
	for _, r := range rs {
		if slices.Contains(r.Users, member) {
			out = append(out, r.Name)
		}
	}
	return out
}

// reacted decides whether the login's reactions after the write match it,
// and the name Slack stored: the given one, or the one reaction that
// changed when Slack stored an alias under its canonical name.
func reacted(name string, before, after []string, add, unchanged bool) (string, bool) {
	if add {
		if slices.Contains(after, name) {
			return name, true
		}
		gained := minus(after, before)
		if len(gained) == 1 {
			return gained[0], true
		}
		return name, unchanged && len(after) > 0
	}
	if slices.Contains(after, name) {
		return name, false
	}
	if slices.Contains(before, name) || unchanged {
		return name, true
	}
	lost := minus(before, after)
	if len(lost) == 1 {
		return lost[0], true
	}
	return name, false
}

func minus(a, b []string) []string {
	var out []string
	for _, s := range a {
		if !slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}
