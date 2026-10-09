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
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// standardSection is the type of the member's own sections.
const standardSection = "standard"

// sectionTarget is the stored target of a section write.
type sectionTarget struct {
	Section       string   `json:"section,omitempty"`
	Name          string   `json:"name,omitempty"`
	Emoji         string   `json:"emoji,omitempty"`
	After         string   `json:"after,omitempty"`
	Conversations []string `json:"conversations,omitempty"`
}

const verifySections = "wait a few seconds for the live feed, then check `slack-cli sections list`"

// SectionCreate creates a section; Slack places it last.
func (m *Mutator) SectionCreate(ctx context.Context, l Login, req wire.SectionCreateRequest) (any, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, failure.New(failure.Usage, "the section has no name", "pass the new section's name")
	}
	var id string
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpSectionCreate,
		target: sectionTarget{Name: name, Emoji: req.Emoji},
		verify: verifySections,
		send: func(ctx context.Context) (any, error) {
			var err error
			id, err = l.Slack.CreateSection(ctx, name, req.Emoji)
			return okSummary(map[string]any{"channel_section_id": id}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			s, err := l.Slack.Section(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			if s.Name != name {
				return nil, nil, &mismatch{message: fmt.Sprintf("Slack's section %s is named %q", id, s.Name), observed: sectionObserved(s)}
			}
			return sectionWritten(req.AttemptID, s)
		},
	})
}

// SectionRename renames one of the login's sections, keeping its emoji and
// place.
func (m *Mutator) SectionRename(ctx context.Context, l Login, req wire.SectionRenameRequest) (any, error) {
	name := strings.TrimSpace(req.Name)
	if err := checkSectionID(req.Section); err != nil {
		return nil, err
	}
	if name == "" {
		return nil, failure.New(failure.Usage, "the new name is empty", "pass the section id and its new name")
	}
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpSectionRename,
		target: sectionTarget{Section: req.Section, Name: name},
		verify: verifySections,
		send: func(ctx context.Context) (any, error) {
			cur, err := ownSection(ctx, l.Slack, req.Section)
			if err != nil {
				return nil, err
			}
			// users.channelSections.set replaces name, emoji, and place.
			return okSummary(nil), l.Slack.SetSection(ctx, cur.ID, name, cur.Emoji, nextOf(cur))
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			s, err := l.Slack.Section(ctx, req.Section)
			if err != nil {
				return nil, nil, err
			}
			if s.Name != name {
				return nil, nil, &mismatch{message: fmt.Sprintf("Slack's section is named %q", s.Name), observed: sectionObserved(s)}
			}
			return sectionWritten(req.AttemptID, s)
		},
	})
}

// SectionMove places one of the login's sections right after another.
func (m *Mutator) SectionMove(ctx context.Context, l Login, req wire.SectionMoveRequest) (any, error) {
	if err := checkSectionID(req.Section); err != nil {
		return nil, err
	}
	if err := checkSectionID(req.After); err != nil {
		return nil, err
	}
	if req.Section == req.After {
		return nil, failure.New(failure.Usage, "a section cannot move after itself", "pass another section's id to --after")
	}
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpSectionMove,
		target: sectionTarget{Section: req.Section, After: req.After},
		verify: verifySections,
		send: func(ctx context.Context) (any, error) {
			cur, err := ownSection(ctx, l.Slack, req.Section)
			if err != nil {
				return nil, err
			}
			after, err := l.Slack.Section(ctx, req.After)
			if err != nil {
				return nil, err
			}
			// Slack places a section right before its next; none means last.
			next := nextOf(after)
			if next == cur.ID {
				next = nextOf(cur)
			}
			return okSummary(nil), l.Slack.SetSection(ctx, cur.ID, cur.Name, cur.Emoji, next)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			after, err := l.Slack.Section(ctx, req.After)
			if err != nil {
				return nil, nil, err
			}
			if nextOf(after) != req.Section {
				return nil, nil, &mismatch{
					message:  fmt.Sprintf("Slack places %q after %s", nextOf(after), req.After),
					observed: map[string]any{"after": req.After, "next": nextOf(after)},
				}
			}
			s, err := l.Slack.Section(ctx, req.Section)
			if err != nil {
				return nil, nil, err
			}
			return sectionWritten(req.AttemptID, s)
		},
	})
}

// SectionDelete deletes one of the login's sections; Slack moves its
// conversations back to the built-in sections.
func (m *Mutator) SectionDelete(ctx context.Context, l Login, req wire.SectionTarget) (any, error) {
	if err := checkSectionID(req.Section); err != nil {
		return nil, err
	}
	return m.run(ctx, l, req.AttemptID, operation{
		name:   wire.OpSectionDelete,
		target: sectionTarget{Section: req.Section},
		verify: verifySections,
		send: func(ctx context.Context) (any, error) {
			if _, err := ownSection(ctx, l.Slack, req.Section); err != nil {
				return nil, err
			}
			return okSummary(nil), l.Slack.DeleteSection(ctx, req.Section)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			s, err := l.Slack.Section(ctx, req.Section)
			if se, ok := errors.AsType[*slackapi.SlackError](err); ok && se.Code == "section_not_found" {
				raw, err := slackEvent(map[string]any{"type": personal.KindSectionDeleted, "channel_section_id": req.Section})
				reply := wire.SectionDeleted(req)
				return reply, []apply.Event{{Kind: personal.KindSectionDeleted, Raw: raw}}, err
			}
			if err != nil {
				return nil, nil, err
			}
			return nil, nil, &mismatch{message: "Slack still has the section", observed: sectionObserved(s)}
		},
	})
}

// SectionChannels moves conversations into a section (insert) or out of it.
// Slack keeps a conversation in one section, so inserting takes it out of
// any other.
func (m *Mutator) SectionChannels(ctx context.Context, l Login, req wire.SectionChannelsRequest, insert bool) (any, error) {
	if err := checkSectionID(req.Section); err != nil {
		return nil, err
	}
	var ids []string
	for _, q := range req.Conversations {
		c, err := m.Reads.OneConversation(ctx, l.Reads, q)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(ids, c.ID) {
			ids = append(ids, c.ID)
		}
	}
	if len(ids) == 0 {
		return nil, failure.New(failure.Usage, "no conversation named", "pass the section id, then one or more conversations")
	}
	slices.Sort(ids)
	op, kind := wire.OpSectionRemove, personal.KindSectionChannelsRemoved
	if insert {
		op, kind = wire.OpSectionAdd, personal.KindSectionChannelsUpserted
	}
	return m.run(ctx, l, req.AttemptID, operation{
		name:   op,
		target: sectionTarget{Section: req.Section, Conversations: ids},
		verify: verifySections,
		send: func(ctx context.Context) (any, error) {
			if insert {
				return okSummary(nil), l.Slack.SectionChannels(ctx, req.Section, ids, nil)
			}
			return okSummary(nil), l.Slack.SectionChannels(ctx, req.Section, nil, ids)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			s, err := l.Slack.Section(ctx, req.Section)
			if err != nil {
				return nil, nil, err
			}
			var wrong []string
			for _, id := range ids {
				if slices.Contains(s.ChannelIDs.IDs, id) != insert {
					wrong = append(wrong, id)
				}
			}
			if len(wrong) > 0 && insert && s.ChannelIDs.Cursor != "" {
				return nil, nil, fmt.Errorf("section %s lists more conversations than its first page; %v not on it", req.Section, wrong)
			}
			if len(wrong) == 0 && !insert && s.ChannelIDs.Cursor != "" {
				return nil, nil, fmt.Errorf("section %s lists more conversations than its first page, so their absence from it proves nothing", req.Section)
			}
			if len(wrong) > 0 {
				return nil, nil, &mismatch{
					message:  fmt.Sprintf("Slack's section %s does not reflect %v", req.Section, wrong),
					observed: sectionObserved(s),
				}
			}
			reply, _, err := sectionWritten(req.AttemptID, s)
			if err != nil {
				return nil, nil, err
			}
			raw, err := slackEvent(map[string]any{"type": kind, "channel_section_id": req.Section, "channel_ids": ids})
			return reply, []apply.Event{{Kind: kind, Raw: raw}}, err
		},
	})
}

func checkSectionID(id string) error {
	if strings.TrimSpace(id) == "" {
		return failure.New(failure.Usage, "no section id", "pass the id field of a section from `slack-cli sections list`")
	}
	return nil
}

// ownSection reads a section and refuses Slack's built-in ones.
func ownSection(ctx context.Context, c *slackapi.Client, id string) (slackapi.ChannelSection, error) {
	s, err := c.Section(ctx, id)
	if err != nil {
		return s, err
	}
	if s.Type != standardSection {
		return s, failure.New(failure.Usage,
			fmt.Sprintf("section %s is Slack's built-in %s section; only your own sections are renamed, moved, or deleted", id, s.Type),
			"pick a section of type standard from `slack-cli sections list`")
	}
	return s, nil
}

func nextOf(s slackapi.ChannelSection) string {
	if s.NextID == nil {
		return ""
	}
	return *s.NextID
}

func sectionObserved(s slackapi.ChannelSection) map[string]any {
	return map[string]any{"id": s.ID, "name": s.Name, "type": s.Type, "next": nextOf(s), "conversations": s.ChannelIDs.IDs}
}

// sectionWritten replies with the section as Slack holds it and the event
// that stores its own fields.
func sectionWritten(id string, s slackapi.ChannelSection) (any, []apply.Event, error) {
	reply := wire.SectionWritten{AttemptID: id, Section: reads.SectionRecord(personal.Section(&s))}
	raw, err := slackEvent(map[string]any{
		"type": personal.KindSectionUpserted, "channel_section_id": s.ID, "channel_section_type": s.Type, "name": s.Name,
		"emoji": s.Emoji, "next_channel_section_id": s.NextID, "last_update": s.LastUpdated,
	})
	return reply, []apply.Event{{Kind: personal.KindSectionUpserted, Raw: raw}}, err
}
