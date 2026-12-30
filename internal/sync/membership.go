package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"

	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// MembershipRefresh is how often the conversations listing runs again after
// bootstrap, to observe joins, leaves, and new channels.
const MembershipRefresh = time.Hour

// listing pages conversations.list. Each page stores the conversations and
// their observed membership; the last page marks member conversations Slack
// no longer lists as left. Slack lists every public channel, but private
// and group conversations only to members, so absence means a leave.
type listing struct {
	cursor  string
	seen    map[string]bool
	started time.Time
}

// step lists one page and reports whether the listing ended. A repeated
// cursor would loop; the listing then fails and restarts from the top.
func (l *listing) step(ctx context.Context, c *crawl) (bool, error) {
	if l.seen == nil {
		l.seen, l.started = map[string]bool{}, c.now()
	}
	page, err := c.login.Client().ConversationsList(ctx, slackapi.ConversationsParams{Types: conversationTypes, Cursor: l.cursor})
	if err != nil {
		return false, err
	}
	self := c.login.UserID()
	if err := c.write(ctx, func(tx *store.TeamTx) error {
		for i := range page.Conversations {
			conv := apply.Conversation(&page.Conversations[i])
			l.seen[conv.ID] = true
			if err := tx.UpsertConversation(conv); err != nil {
				return err
			}
			found, err := coverage.Found(ctx, tx.SQL(), tx.Team(), conv.ID, tx.Now())
			if err != nil {
				return err
			}
			if found {
				tx.MarkCoverage()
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
	next := page.Metadata.NextCursor
	if next != "" && next == l.cursor {
		*l = listing{}
		return false, fmt.Errorf("slack returned cursor %q twice; listing restarts", next)
	}
	l.cursor = next
	if next != "" {
		return false, nil
	}
	if err := l.markLeft(ctx, c); err != nil {
		return false, err
	}
	c.mu.Lock()
	c.listedAt = l.started
	c.mu.Unlock()
	*l = listing{}
	return true, nil
}

// markLeft records a leave for every private or group conversation the
// archive holds as joined and the finished listing did not include.
func (l *listing) markLeft(ctx context.Context, c *crawl) error {
	rows, err := coverage.List(ctx, c.store.Reader(), c.login.TeamID())
	if err != nil {
		return err
	}
	var left []string
	for i := range rows {
		r := &rows[i]
		kind := store.Kind(r.Kind)
		if r.Joined && (kind == store.KindPrivate || kind == store.KindGroupDM) && !l.seen[r.ConversationID] {
			left = append(left, r.ConversationID)
		}
	}
	if len(left) == 0 {
		return nil
	}
	return c.write(ctx, func(tx *store.TeamTx) error {
		for _, id := range left {
			if _, err := tx.SetMembership(id, false); err != nil {
				return err
			}
		}
		return nil
	})
}

// refresh lists conversations again once MembershipRefresh has passed, and
// lists conversations or users again when the feed went live after the
// listing started: changes made while it was down were not applied.
type refresh struct {
	c             *crawl
	conversations bool
	users         bool
	l             listing
	u             userListing
}

func (r *refresh) Key() string  { return "conversations" }
func (r *refresh) Class() Class { return ClassBootstrap }

func (r *refresh) Step(ctx context.Context) (bool, error) {
	if r.conversations {
		ended, err := r.l.step(ctx, r.c)
		if !ended {
			return false, err
		}
		r.conversations = false
		return !r.users, nil
	}
	return r.u.step(ctx, r.c)
}

// relist brings the next listing refresh forward for a conversation an
// event named that the store lacks, once per conversation per crawl.
func (c *crawl) relist(conversation string) {
	c.mu.Lock()
	due := c.bootstrapped && !c.relisted[conversation]
	if due {
		c.relisted[conversation] = true
		c.listedAt = time.Time{}
	}
	c.mu.Unlock()
	if due {
		c.sched.Replan()
	}
}

// planListing returns bootstrap until it finished, then the refresh unit
// when due, and when the next refresh comes due. Callers hold c.mu.
func (c *crawl) planListing() ([]Unit, time.Time) {
	if !c.bootstrapped {
		return []Unit{&bootstrap{c: c}}, time.Time{}
	}
	at := c.listedAt.Add(MembershipRefresh)
	conversations, users := !c.now().Before(at), false
	if c.live {
		conversations = conversations || c.listedAt.Before(c.liveSince)
		users = c.usersListedAt.Before(c.liveSince)
	}
	if !conversations && !users {
		return nil, at
	}
	return []Unit{&refresh{c: c, conversations: conversations, users: users}}, time.Time{}
}

// groupMembers stores the members of group DMs that have none, one
// conversations.members call per step. Slack fixes a group DM's members
// when it is created, so each is read once; one Slack refuses is skipped
// for the rest of the run.
type groupMembers struct{ c *crawl }

func (g *groupMembers) Key() string  { return "group_members" }
func (g *groupMembers) Class() Class { return ClassBootstrap }

func (g *groupMembers) Step(ctx context.Context) (bool, error) {
	c := g.c
	id, err := c.nextGroup(ctx)
	if err != nil || id == "" {
		return id == "", err
	}
	members, err := c.login.Client().ConversationsMembers(ctx, id)
	if _, refused := errors.AsType[*slackapi.SlackError](err); refused || (err == nil && len(members) == 0) {
		c.log.Warn("group DM members unavailable", "conversation", id, "error", err)
		c.mu.Lock()
		c.groupsTried[id] = true
		c.mu.Unlock()
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return false, c.write(ctx, func(tx *store.TeamTx) error { return tx.SetMembers(id, members) })
}

// nextGroup returns a group DM without stored members not yet tried this
// run; "" when none is left.
func (c *crawl) nextGroup(ctx context.Context) (string, error) {
	ids, err := c.store.GroupDMsWithoutMembers(ctx, c.login.TeamID())
	if err != nil {
		return "", err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range ids {
		if !c.groupsTried[id] {
			return id, nil
		}
	}
	return "", nil
}
