package mutate

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// maxGroupMembers is how many members besides the login a group DM holds.
const maxGroupMembers = 8

// Open opens a DM with one member, or a group DM with several. Naming only
// the login itself opens its self-DM.
func (m *Mutator) Open(ctx context.Context, l Login, req wire.ConversationOpenRequest) (any, error) {
	var ids []string
	for _, q := range req.Members {
		u, err := m.Reads.OneMember(ctx, l.Reads, q)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, u.ID) {
			ids = append(ids, u.ID)
		}
	}
	if len(ids) > 1 {
		ids = slices.DeleteFunc(ids, func(id string) bool { return id == l.UserID })
	}
	switch {
	case len(ids) == 0:
		return nil, failure.New(failure.Usage, "no member named", "pass --member once for a DM, or several times for a group DM")
	case len(ids) > maxGroupMembers:
		return nil, failure.New(failure.Usage, fmt.Sprintf("%d members is more than a group DM holds", len(ids)),
			fmt.Sprintf("name at most %d members besides yourself", maxGroupMembers))
	}
	slices.Sort(ids)
	kind := "dm"
	if len(ids) > 1 {
		kind = "group_dm"
	}
	var id string
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpConversationOpen,
		target: map[string]any{"members": ids},
		verify: "wait a few seconds for the live feed, then look for the conversation in `slack-cli conversations list`",
		send: func(ctx context.Context) (any, error) {
			c, err := l.Slack.OpenConversation(ctx, ids)
			id = c.ID
			return okSummary(map[string]any{"channel": c.ID}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			info, err := l.Slack.ConversationInfo(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			ok := info.IsMPIM
			if kind == "dm" {
				ok = info.IsIM && info.User == ids[0]
			}
			if !ok {
				return nil, nil, &mismatch{
					message:  "Slack's conversation is not the requested " + kind,
					observed: map[string]any{"id": info.ID, "is_im": info.IsIM, "is_mpim": info.IsMPIM, "user": info.User},
				}
			}
			reply := wire.ConversationOpened{AttemptID: req.AttemptID, Conversation: info.ID, ConversationKind: kind, Members: ids}
			ev := map[string]any{"type": "mpim_open", "channel": info.Raw}
			if kind == "dm" {
				ev = map[string]any{"type": "im_open", "user": info.User, "channel": info.Raw}
			}
			raw, err := slackEvent(ev)
			return reply, []apply.Event{{Kind: ev["type"].(string), Raw: raw}}, err
		},
	})
}

// SetMember joins or leaves a channel.
func (m *Mutator) SetMember(ctx context.Context, l Login, req wire.ConversationTarget, join bool) (any, error) {
	conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
	if err != nil {
		return nil, err
	}
	if conv.Kind == store.KindDM || (join && conv.Kind == store.KindGroupDM) {
		return nil, failure.New(failure.Usage, fmt.Sprintf("%s is a direct conversation; only channels are joined or left", conv.ID),
			"open a DM or group DM with `slack-cli conversations open --member <member>`")
	}
	op, joinedKind, leftKind := wire.OpConversationLeave, "channel_joined", "channel_left"
	if join {
		op = wire.OpConversationJoin
	}
	if conv.Kind == store.KindPrivate || conv.Kind == store.KindGroupDM {
		joinedKind, leftKind = "group_joined", "group_left"
	}
	var unchanged bool
	return m.run(ctx, l, req.AttemptID, operation{
		name:   op,
		target: messageTarget{Conversation: conv.ID},
		verify: fmt.Sprintf("wait a few seconds for the live feed, then check joined in `slack-cli conversations get %s`", conv.ID),
		send: func(ctx context.Context) (any, error) {
			var err error
			if join {
				_, unchanged, err = l.Slack.JoinConversation(ctx, conv.ID)
			} else {
				unchanged, err = l.Slack.LeaveConversation(ctx, conv.ID)
			}
			return okSummary(map[string]any{"unchanged": unchanged}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			info, err := l.Slack.ConversationInfo(ctx, conv.ID)
			if se, ok := errors.AsType[*slackapi.SlackError](err); ok && se.Code == "channel_not_found" && !join && conv.Kind != store.KindChannel {
				// A private conversation is invisible once left.
				info, err = slackapi.Conversation{ID: conv.ID}, nil
			}
			if err != nil {
				return nil, nil, err
			}
			if info.IsMember != join {
				return nil, nil, &mismatch{
					message:  fmt.Sprintf("Slack reports is_member %t", info.IsMember),
					observed: map[string]any{"id": conv.ID, "is_member": info.IsMember},
				}
			}
			reply := wire.MembershipChanged{AttemptID: req.AttemptID, Conversation: conv.ID, Member: join, Unchanged: unchanged}
			ev := map[string]any{"type": leftKind, "channel": conv.ID}
			if join {
				ev = map[string]any{"type": joinedKind, "channel": info.Raw}
			}
			raw, err := slackEvent(ev)
			return reply, []apply.Event{{Kind: ev["type"].(string), Raw: raw}}, err
		},
	})
}
