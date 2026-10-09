package sync

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// users fetches message authors missing from the store with users.info, one
// per step, under the login's pace clock, until no stored author lacks a
// users row. It runs in the bootstrap class:
// identity comes before more history.
type users struct{ c *crawl }

func (u *users) Key() string  { return "users" }
func (u *users) Class() Class { return ClassBootstrap }

func (u *users) Step(ctx context.Context) (bool, error) {
	c := u.c
	c.mu.Lock()
	var id string
	for m := range c.missing {
		id = m
		break
	}
	c.mu.Unlock()
	if id == "" {
		more, err := u.refill(ctx)
		return !more, err
	}
	// users.list may have stored the author since it was queued.
	still, err := c.store.MissingUsers(ctx, c.login.TeamID(), []string{id}, 1)
	if err != nil {
		return false, err
	}
	if len(still) == 0 {
		c.mu.Lock()
		delete(c.missing, id)
		c.mu.Unlock()
		return false, nil
	}
	info, err := c.login.Client().UsersInfo(ctx, id)
	if _, ok := errors.AsType[*slackapi.SlackError](err); ok {
		// user_not_found and the like: Slack cannot name this author now.
		c.mu.Lock()
		delete(c.missing, id)
		c.tried[id] = true
		c.mu.Unlock()
		c.log.Info("users.info could not resolve a message author", "user", id, "error", err)
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if err := c.write(ctx, func(tx *store.TeamTx) error { return tx.UpsertUser(apply.User(info)) }); err != nil {
		return false, err
	}
	c.mu.Lock()
	delete(c.missing, id)
	c.mu.Unlock()
	return false, nil
}

// refill queues the next batch of stored authors without a users row,
// skipping those users.info could not resolve, and reports whether any came.
func (u *users) refill(ctx context.Context) (bool, error) {
	c := u.c
	c.mu.Lock()
	tried := len(c.tried)
	c.mu.Unlock()
	missing, err := c.store.MissingUsers(ctx, c.login.TeamID(), nil, tried+missingUsersBatch)
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, id := range missing {
		if !c.tried[id] {
			c.missing[id] = true
		}
	}
	return len(c.missing) > 0, nil
}

// userListing pages users.list into the store. Its last page records when
// the listing started as the members directory's listing time.
type userListing struct {
	cursor  string
	started time.Time
}

// step lists one page and reports whether the listing ended. A repeated
// cursor would loop; the listing then fails and restarts from the top.
func (l *userListing) step(ctx context.Context, c *crawl) (bool, error) {
	if l.cursor == "" {
		l.started = c.now()
	}
	page, err := c.login.Client().UsersList(ctx, 0, l.cursor)
	if err != nil {
		return false, err
	}
	if err := c.write(ctx, func(tx *store.TeamTx) error {
		for i := range page.Members {
			if err := tx.UpsertUser(apply.User(&page.Members[i])); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		return false, err
	}
	next := page.Metadata.NextCursor
	if next != "" && next == l.cursor {
		*l = userListing{}
		return false, fmt.Errorf("slack returned cursor %q twice; listing restarts", next)
	}
	l.cursor = next
	if next != "" {
		return false, nil
	}
	c.mu.Lock()
	c.usersListedAt = l.started
	c.mu.Unlock()
	*l = userListing{}
	return true, nil
}
