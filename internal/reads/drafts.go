package reads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// DraftRecord renders a native record without consulting local state or Slack.
func DraftRecord(d slackapi.Draft, files []slackapi.FileObject) (wire.Draft, error) {
	dest, err := d.Destination()
	if err != nil {
		return wire.Draft{}, err
	}
	out := wire.Draft{
		ID: d.ID, Version: d.Version, State: "ordinary", Attached: !d.FromComposer,
		Conversation: dest.Channel, ThreadTS: dest.ThreadTS, Broadcast: dest.Broadcast,
		Text: normalize.FlattenBlocks(d.Blocks), Blocks: d.Blocks, Files: []wire.File{}, Attachments: d.Attachments,
	}
	if dest.Channel == "" {
		out.Members = dest.Users
	}
	if d.Scheduled > 0 {
		out.State = "scheduled"
		out.ScheduledAt = unix(d.Scheduled)
	}
	byID := map[string]slackapi.FileObject{}
	for _, f := range files {
		byID[f.ID] = f
	}
	for _, id := range d.FileIDs {
		f := byID[id]
		out.Files = append(out.Files, wire.File{ID: id, Name: f.Name, Title: f.Title, Mimetype: f.Mimetype, Size: f.Size})
	}
	return out, nil
}

func storedDraft(row userstate.Draft) (wire.Draft, error) {
	var d slackapi.Draft
	if err := json.Unmarshal(row.Raw, &d); err != nil {
		return wire.Draft{}, err
	}
	var files []slackapi.FileObject
	if len(row.Files) > 0 {
		if err := json.Unmarshal(row.Files, &files); err != nil {
			return wire.Draft{}, err
		}
	}
	return DraftRecord(d, files)
}

// draftFreshness is hydrating until the first complete draft listing.
func (r *Reader) draftFreshness(ctx context.Context, s Scope) ([]wire.Freshness, error) {
	status, err := userstate.GetDraftRefresh(r.Store, ctx, s.TeamID, s.UserID)
	if err != nil {
		return nil, err
	}
	return r.Present(ctx, s, directoryBlock(wire.ScopeDrafts, status.ListedAt))
}

// Drafts lists active drafts from the archive only, including scheduled drafts.
func (r *Reader) Drafts(ctx context.Context, s Scope, q wire.DraftsQuery) (wire.DraftList, error) {
	if q.Limit == 0 {
		q.Limit = 100
	}
	scope := s.TeamID + "/" + s.UserID
	after, err := cursor(q.Cursor, wire.CommandDraftsList, scope)
	if err != nil {
		return wire.DraftList{}, err
	}
	if q.Cursor != "" {
		_, versionErr := slackapi.DraftSuccessor(after.After)
		if after.ID == "" || after.Dir != "desc" || versionErr != nil {
			return wire.DraftList{}, failure.New(failure.Usage, "--cursor is not a cursor slack-cli issued", "use next_cursor from `slack-cli drafts list` for this login")
		}
	}
	rows, err := userstate.Drafts(r.Store, ctx, s.TeamID, s.UserID, after.After, after.ID, q.Limit+1)
	if err != nil {
		return wire.DraftList{}, err
	}
	rows, more := page(rows, q.Limit)
	out := wire.DraftList{Items: make([]wire.Draft, 0, len(rows))}
	for _, row := range rows {
		item, err := storedDraft(row)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, item)
	}
	if more {
		last := rows[len(rows)-1]
		out.NextCursor = wire.Cursor{Command: wire.CommandDraftsList, Scope: scope, After: last.Version, ID: last.ID, Dir: "desc"}.Encode()
	}
	out.Freshness, err = r.draftFreshness(ctx, s)
	return out, err
}

// Draft reads one active draft without contacting Slack or waiting for sync.
func (r *Reader) Draft(ctx context.Context, s Scope, id string) (wire.DraftReply, error) {
	if id == "" {
		return wire.DraftReply{}, failure.New(failure.Usage, "a draft ID is required", "pass an id from `slack-cli drafts list`")
	}
	row, err := userstate.GetDraft(r.Store, ctx, s.TeamID, s.UserID, id)
	if errors.Is(err, store.ErrNotFound) || (err == nil && (!row.Present || row.Deleted || row.Sent)) {
		return wire.DraftReply{}, failure.New(failure.NotFound, fmt.Sprintf("draft %q is not active in the local archive", id), "run `slack-cli drafts list` to see active drafts; the local copy may be behind Slack, and a sent or deleted draft cannot be edited")
	}
	if err != nil {
		return wire.DraftReply{}, err
	}
	var out wire.DraftReply
	out.Draft, err = storedDraft(row)
	if err != nil {
		return out, err
	}
	out.Freshness, err = r.draftFreshness(ctx, s)
	return out, err
}
