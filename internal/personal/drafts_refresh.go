package personal

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

type draftsRefresh struct {
	user    string
	started time.Time
	next    string
	seen    map[string]bool
	drafts  map[string]slackapi.Draft
	files   map[string]slackapi.FileObject
}

func (r *draftsRefresh) reset() { *r = draftsRefresh{user: r.user} }

func (r *draftsRefresh) failed(ctx context.Context, write Writer, cause error) (bool, error) {
	r.reset()
	record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	err := write(record, func(tx *store.TeamTx) error { return userstate.StaleDrafts(tx, r.user) })
	return false, errors.Join(cause, err)
}

func (r *draftsRefresh) Step(ctx context.Context, c *slackapi.Client, write Writer) (bool, error) {
	if r.started.IsZero() {
		r.started = time.Now()
		r.seen = map[string]bool{}
		r.drafts = map[string]slackapi.Draft{}
		r.files = map[string]slackapi.FileObject{}
		if err := write(ctx, func(tx *store.TeamTx) error { return userstate.BeginDraftRefresh(tx, r.user, r.started) }); err != nil {
			return r.failed(ctx, write, err)
		}
	}
	page, err := c.Drafts(ctx, r.next, 100)
	if err != nil {
		return r.failed(ctx, write, err)
	}
	for _, d := range page.Drafts {
		if d.ID == "" || d.UserID != r.user {
			return r.failed(ctx, write, fmt.Errorf("invalid draft list from Slack; drafts may be out of date"))
		}
		if _, err := slackapi.DraftSuccessor(d.Version); err != nil {
			return r.failed(ctx, write, err)
		}
		if old, ok := r.drafts[d.ID]; !ok || store.CompareTS(d.Version, old.Version) > 0 {
			r.drafts[d.ID] = d
		}
	}
	for _, f := range page.Files {
		r.files[f.ID] = f
	}
	if page.HasMore {
		if len(page.Drafts) == 0 {
			return r.failed(ctx, write, fmt.Errorf("incomplete draft list from Slack; drafts may be out of date"))
		}
		next := page.Drafts[len(page.Drafts)-1].Version
		if r.seen[next] || (r.next != "" && store.CompareTS(next, r.next) >= 0) {
			return r.failed(ctx, write, fmt.Errorf("incomplete draft list from Slack; drafts may be out of date"))
		}
		r.seen[next] = true
		r.next = next
		return false, nil
	}
	files := make([]slackapi.FileObject, 0, len(r.files))
	for _, f := range r.files {
		files = append(files, f)
	}
	err = write(ctx, func(tx *store.TeamTx) error {
		rows := make([]userstate.Draft, 0, len(r.drafts))
		for _, d := range r.drafts {
			row, err := DraftRow(d, files, tx.Team(), r.user, r.started)
			if err != nil {
				return err
			}
			rows = append(rows, row)
		}
		return userstate.ReplaceDrafts(tx, r.user, rows, r.started)
	})
	if errors.Is(err, userstate.ErrRefreshRaced) {
		r.reset()
		return false, nil
	}
	if err != nil {
		return r.failed(ctx, write, err)
	}
	r.reset()
	return true, nil
}
