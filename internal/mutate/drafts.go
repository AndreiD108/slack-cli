package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/reads"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// CreateDraft creates an ordinary attached draft without publishing anything.
func (m *Mutator) CreateDraft(ctx context.Context, l Login, req wire.DraftCreateRequest) (any, error) {
	blocks, err := draftContent(req.DraftContent)
	if err != nil {
		return nil, err
	}
	if !draftHasContent(blocks) && len(req.Files) == 0 {
		return nil, draftEmpty()
	}
	if req.ThreadTS != "" {
		if err := checkTS("thread_ts", req.ThreadTS); err != nil {
			return nil, err
		}
	} else if req.Broadcast {
		return nil, failure.New(failure.Usage, "--broadcast needs --thread-ts", "pass the parent ts with --thread-ts, or omit --broadcast")
	}
	files, err := m.prepareDraftFiles(ctx, req.AttemptID, req.DraftContent)
	if err != nil {
		return nil, err
	}
	var want slackapi.Draft
	var accepted slackapi.DraftReply
	return m.run(ctx, l, req.AttemptID, operation{
		name: wire.OpDraftCreate, target: req, verify: draftVerify(req.AttemptID), allowance: allowanceFor(files),
		send: func(ctx context.Context) (any, error) {
			conv, err := m.Reads.OneConversation(ctx, l.Reads, req.Conversation)
			if err != nil {
				return nil, err
			}
			if err := draftDestinationFree(ctx, l, conv.ID, req.ThreadTS); err != nil {
				return nil, err
			}
			ids, _, err := m.uploadDraftFiles(ctx, l, req.AttemptID, files)
			if err != nil {
				return nil, err
			}
			dest, err := json.Marshal([]slackapi.DraftDestination{{Channel: conv.ID, ThreadTS: req.ThreadTS, Broadcast: req.Broadcast}})
			if err != nil {
				return nil, err
			}
			if len(blocks) == 0 {
				blocks, err = draftEmptyBlocks()
				if err != nil {
					return nil, err
				}
			}
			want = slackapi.Draft{ClientMsgID: draftUUID(), Blocks: blocks, Destinations: dest, FileIDs: ids, FromComposer: false}
			accepted, err = l.Slack.CreateDraft(ctx, want)
			want.ID = accepted.Draft.ID
			return okSummary(map[string]any{"draft_id": want.ID, "files": ids}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			return m.checkDraftWrite(ctx, l, req.AttemptID, want, accepted, "", false)
		},
	})
}

// EditDraft changes only the ordinary revision explicitly read by the caller.
func (m *Mutator) EditDraft(ctx context.Context, l Login, req wire.DraftEditRequest) (any, error) {
	return m.editDraft(ctx, l, req, false)
}

// EditDraftConsented also permits scheduled content changes, preserving the time.
func (m *Mutator) EditDraftConsented(ctx context.Context, l Login, req wire.DraftEditRequest) (any, error) {
	return m.editDraft(ctx, l, req, true)
}

func (m *Mutator) editDraft(ctx context.Context, l Login, req wire.DraftEditRequest, allowScheduled bool) (any, error) {
	if err := checkDraftTarget(req.ID, req.Version); err != nil {
		return nil, err
	}
	blocks, err := draftContent(req.DraftContent)
	if err != nil {
		return nil, err
	}
	if req.Text == nil && len(req.Blocks) == 0 && len(req.Files) == 0 && len(req.RemoveFiles) == 0 {
		return nil, failure.New(failure.Usage, "draft edit has no change", "pass --text, --blocks, --file, or --remove-file")
	}
	files, err := m.prepareDraftFiles(ctx, req.AttemptID, req.DraftContent)
	if err != nil {
		return nil, err
	}
	var want slackapi.Draft
	var accepted slackapi.DraftReply
	return m.run(ctx, l, req.AttemptID, operation{
		name: wire.OpDraftEdit, target: req, verify: draftVerify(req.AttemptID), allowance: allowanceFor(files),
		send: func(ctx context.Context) (any, error) {
			original, err := activeDraft(ctx, l, req.ID, req.Version, allowScheduled)
			if err != nil {
				return nil, err
			}
			if err := m.pinDraft(ctx, req.AttemptID, original.Draft); err != nil {
				return nil, err
			}
			want = original.Draft
			for _, id := range req.RemoveFiles {
				if !slices.Contains(want.FileIDs, id) {
					return nil, failure.New(failure.Conflict, "the draft does not contain an attachment selected for removal", "read `slack-cli drafts get "+req.ID+"` and use its file IDs and version")
				}
			}
			want.FileIDs = slices.DeleteFunc(slices.Clone(want.FileIDs), func(id string) bool { return slices.Contains(req.RemoveFiles, id) })
			if req.Text != nil || len(req.Blocks) > 0 {
				want.Blocks = blocks
			}
			if !draftHasContent(want.Blocks) && len(want.FileIDs) == 0 && len(files) == 0 {
				return nil, draftEmpty()
			}
			ids, _, err := m.uploadDraftFiles(ctx, l, req.AttemptID, files)
			if err != nil {
				return nil, err
			}
			want.FileIDs = append(want.FileIDs, ids...)
			accepted, err = l.Slack.UpdateDraft(ctx, want, req.Version)
			return okSummary(map[string]any{"draft_id": req.ID, "files": ids}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			return m.checkDraftWrite(ctx, l, req.AttemptID, want, accepted, req.Version, false)
		},
	})
}

// DeleteDraft removes an ordinary draft without deleting any referenced file.
func (m *Mutator) DeleteDraft(ctx context.Context, l Login, req wire.DraftTarget) (any, error) {
	return m.deleteDraft(ctx, l, req, false)
}

// DeleteDraftConsented also permits cancellation of a scheduled draft.
func (m *Mutator) DeleteDraftConsented(ctx context.Context, l Login, req wire.DraftTarget) (any, error) {
	return m.deleteDraft(ctx, l, req, true)
}

func (m *Mutator) deleteDraft(ctx context.Context, l Login, req wire.DraftTarget, allowScheduled bool) (any, error) {
	if err := checkDraftTarget(req.ID, req.Version); err != nil {
		return nil, err
	}
	var before slackapi.DraftReply
	return m.run(ctx, l, req.AttemptID, operation{
		name: wire.OpDraftDelete, target: req, verify: draftVerify(req.AttemptID),
		send: func(ctx context.Context) (any, error) {
			var err error
			before, err = activeDraft(ctx, l, req.ID, req.Version, allowScheduled)
			if err != nil {
				return nil, err
			}
			if err := m.pinDraft(ctx, req.AttemptID, before.Draft); err != nil {
				return nil, err
			}
			return okSummary(map[string]any{"draft_id": req.ID}), l.Slack.DeleteDraft(ctx, req.ID, req.Version)
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			return m.checkDraftWrite(ctx, l, req.AttemptID, before.Draft, before, req.Version, true)
		},
	})
}

func (m *Mutator) checkDraftWrite(ctx context.Context, l Login, attempt string, want slackapi.Draft, accepted slackapi.DraftReply, before string, deleted bool) (any, []apply.Event, error) {
	if want.ID == "" {
		return nil, nil, fmt.Errorf("slack accepted the draft write without a draft ID")
	}
	observed := time.Now()
	got, err := l.Slack.DraftInfo(ctx, want.ID)
	if err != nil {
		return nil, nil, err
	}
	if err := draftIdentity(l, want.ID, got.Draft); err != nil {
		return nil, nil, err
	}
	delivered := !deleted && want.Scheduled > 0 && got.Draft.Sent && !got.Draft.Deleted
	if delivered {
		if err := sameDraft(want, accepted.Draft, before, false); err != nil {
			return nil, nil, err
		}
	} else if err := sameDraft(want, got.Draft, before, deleted); err != nil {
		return nil, nil, err
	}
	// Info can omit metadata already returned with the accepted write.
	have := map[string]bool{}
	for _, f := range got.Files {
		have[f.ID] = true
	}
	for _, f := range accepted.Files {
		if !have[f.ID] {
			got.Files = append(got.Files, f)
		}
	}
	ev, err := personal.DraftEvent(got, observed)
	if err != nil {
		return nil, nil, err
	}
	if deleted {
		return wire.DraftDeleted{AttemptID: attempt, ID: want.ID, Version: got.Draft.Version}, []apply.Event{ev}, nil
	}
	reported := got.Draft
	if delivered {
		reported = accepted.Draft
	}
	record, err := reads.DraftRecord(reported, got.Files)
	return wire.DraftWritten{AttemptID: attempt, Draft: record}, []apply.Event{ev}, err
}

func draftVerify(attempt string) string {
	return "run `slack-cli attempts get " + attempt + "` to inspect the outcome and private upload IDs, then `slack-cli drafts list` and inspect the draft in Slack before any new attempt"
}
