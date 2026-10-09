package sync

import (
	"context"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// conversationTypes lists every conversation kind. client.userBoot is not
// used for this: it omits is_member and lists only part of the workspace.
var conversationTypes = []string{"public_channel", "private_channel", "mpim", "im"}

const missingUsersBatch = 1000

type bootstrapPhase int

const (
	phaseIdentity bootstrapPhase = iota
	phaseBoot
	phaseCounts
	phaseConversations
	phaseUsers
	phaseMissing
)

// bootstrap reads identity, every conversation with the member's membership,
// and every user, one Slack call per step. It runs once per scheduler start.
// Pages are idempotent upserts, so a restart simply lists again.
type bootstrap struct {
	c      *crawl
	phase  bootstrapPhase
	cursor string
}

func (b *bootstrap) Key() string  { return "bootstrap" }
func (b *bootstrap) Class() Class { return ClassBootstrap }

func (b *bootstrap) Step(ctx context.Context) (bool, error) {
	c, client := b.c, b.c.login.Client()
	switch b.phase {
	case phaseIdentity:
		at, err := client.AuthTest(ctx)
		if err != nil {
			return false, err
		}
		if at.TeamID != c.login.TeamID() || at.UserID != c.login.UserID() {
			return false, fmt.Errorf("auth.test answers team %s user %s; login %s holds team %s user %s",
				at.TeamID, at.UserID, c.login.Name(), c.login.TeamID(), c.login.UserID())
		}
		c.mu.Lock()
		c.verified = true
		c.mu.Unlock()
		c.sched.Replan()
		b.phase = phaseBoot
	case phaseBoot:
		boot, err := client.UserBoot(ctx)
		if optional(err) != nil {
			return false, err
		}
		if err == nil {
			plan := boot.Team.Plan
			c.mu.Lock()
			c.plan = &plan
			c.mu.Unlock()
		}
		b.phase = phaseCounts
	case phaseCounts:
		counts, err := client.Counts(ctx)
		if optional(err) != nil {
			return false, err
		}
		activity := map[string]string{}
		if err == nil {
			for _, list := range [][]slackapi.ConversationCount{counts.Channels, counts.MPIMs, counts.IMs} {
				for _, cc := range list {
					activity[cc.ID] = cc.Latest
				}
			}
		}
		c.mu.Lock()
		c.activity = activity
		c.mu.Unlock()
		b.phase = phaseConversations
	case phaseConversations:
		page, err := client.ConversationsList(ctx, slackapi.ConversationsParams{Types: conversationTypes, Cursor: b.cursor})
		if err != nil {
			return false, err
		}
		self := c.login.UserID()
		if err := c.write(ctx, func(tx *store.TeamTx) error {
			for i := range page.Conversations {
				conv := conversation(&page.Conversations[i])
				if err := tx.UpsertConversation(conv); err != nil {
					return err
				}
				if conv.Kind == store.KindDM && conv.DMUserID != "" {
					if err := tx.SetMembers(conv.ID, dmMembers(self, conv.DMUserID)); err != nil {
						return err
					}
				}
			}
			return nil
		}); err != nil {
			return false, err
		}
		ended, err := b.next(page.Metadata.NextCursor)
		if err != nil {
			return false, err
		}
		if ended {
			b.phase = phaseUsers
		}
	case phaseUsers:
		page, err := client.UsersList(ctx, 0, b.cursor)
		if err != nil {
			return false, err
		}
		if err := c.write(ctx, func(tx *store.TeamTx) error {
			for i := range page.Members {
				if err := tx.UpsertUser(user(&page.Members[i])); err != nil {
					return err
				}
			}
			return nil
		}); err != nil {
			return false, err
		}
		ended, err := b.next(page.Metadata.NextCursor)
		if err != nil {
			return false, err
		}
		if ended {
			b.phase = phaseMissing
		}
	case phaseMissing:
		missing, err := c.store.MissingUsers(ctx, c.login.TeamID(), nil, missingUsersBatch)
		if err != nil {
			return false, err
		}
		c.addMissing(missing)
		c.mu.Lock()
		c.bootstrapped = true
		c.mu.Unlock()
		return true, nil
	}
	return false, nil
}

// next moves to cursor and reports whether the listing ended. A repeated
// cursor would loop; the unit fails and lists again after its backoff.
func (b *bootstrap) next(cursor string) (bool, error) {
	if cursor != "" && cursor == b.cursor {
		b.cursor = ""
		return false, fmt.Errorf("slack returned cursor %q twice; listing restarts", cursor)
	}
	b.cursor = cursor
	return cursor == "", nil
}

// optional passes on failures that must stop bootstrap and drops a Slack
// error from a call bootstrap can do without.
func optional(err error) error {
	if _, ok := errors.AsType[*slackapi.SlackError](err); ok {
		return nil
	}
	return err
}

func dmMembers(self, peer string) []string {
	if self == peer {
		return []string{self}
	}
	return []string{self, peer}
}
