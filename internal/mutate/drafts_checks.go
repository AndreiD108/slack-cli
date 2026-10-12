package mutate

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func draftContent(input wire.DraftContent) (json.RawMessage, error) {
	if input.Text != nil && len(input.Blocks) > 0 {
		return nil, failure.New(failure.Usage, "choose one draft content replacement", "pass --text or --blocks, not both")
	}
	if input.Text != nil {
		return normalize.DraftBlocks(*input.Text)
	}
	if len(input.Blocks) > 0 {
		var blocks []struct {
			Type     string            `json:"type"`
			Elements []json.RawMessage `json:"elements"`
		}
		if err := json.Unmarshal(input.Blocks, &blocks); err != nil || len(blocks) == 0 {
			return nil, failure.New(failure.Usage, "draft blocks are not a non-empty array", "pass a JSON array of native rich_text blocks with --blocks")
		}
		for _, block := range blocks {
			if block.Type != "rich_text" || block.Elements == nil {
				return nil, failure.New(failure.Usage, "drafts need native rich_text blocks", "use --text for Slack mrkdwn, or pass the blocks from `slack-cli drafts get`")
			}
		}
	}
	return input.Blocks, nil
}

func draftEmptyBlocks() (json.RawMessage, error) { return normalize.DraftBlocks("") }
func draftHasContent(blocks json.RawMessage) bool {
	return strings.TrimSpace(normalize.FlattenBlocks(blocks)) != ""
}

func draftEmpty() error {
	return failure.New(failure.Usage, "an ordinary draft needs content or a file", "pass --text, --blocks, or --file; use drafts delete to remove an empty draft")
}

func checkDraftTarget(id, version string) error {
	if strings.TrimSpace(id) == "" {
		return failure.New(failure.Usage, "a draft ID is required", "pass an id from `slack-cli drafts list`")
	}
	if _, err := slackapi.DraftSuccessor(version); err != nil {
		return failure.New(failure.Usage, "a valid --version is required", "pass --version with the version returned by `slack-cli drafts get "+id+"`")
	}
	return nil
}

func draftIdentity(l Login, id string, d slackapi.Draft) error {
	if d.ID != id || d.TeamID != l.Scope.TeamID || d.UserID != l.UserID {
		return failure.New(failure.Conflict, "Slack returned a draft outside the requested identity", "check `slack-cli auth status` and select the intended login")
	}
	if _, err := slackapi.DraftSuccessor(d.Version); err != nil {
		return failure.New(failure.Remote, "Slack returned an invalid draft version", "inspect the draft in Slack, then read it again with `slack-cli drafts get "+id+"`")
	}
	return nil
}

func activeDraft(ctx context.Context, l Login, id, expected string, allowScheduled bool) (slackapi.DraftReply, error) {
	out, err := l.Slack.DraftInfo(ctx, id)
	if err != nil {
		return out, err
	}
	if err := draftIdentity(l, id, out.Draft); err != nil {
		return out, err
	}
	d := out.Draft
	if !d.Active() {
		return out, failure.New(failure.NotFound, "the draft was sent or deleted", "run `slack-cli drafts list` and select an active draft; do not recreate it by retrying this attempt")
	}
	if d.Scheduled > 0 && !allowScheduled {
		return out, failure.New(failure.Consent, "changing a scheduled draft requires consent", "ask the human for the consent code, then rerun with --consent-code <code>")
	}
	if d.Version != expected {
		return out, failure.New(failure.Conflict, "the draft changed after the version you inspected", "read `slack-cli drafts get "+id+"` and review the new content before starting another attempt").WithDetails(map[string]any{"observed": map[string]any{"id": id, "version": d.Version}})
	}
	return out, nil
}

func draftDestinationFree(ctx context.Context, l Login, channel, thread string) error {
	next := ""
	seen := map[string]bool{}
	for {
		page, err := l.Slack.Drafts(ctx, next, 100)
		if err != nil {
			return err
		}
		for _, d := range page.Drafts {
			if err := draftIdentity(l, d.ID, d); err != nil {
				return err
			}
			if !d.Active() || d.FromComposer {
				continue
			}
			dest, err := d.Destination()
			if err != nil {
				return err
			}
			if dest.Channel == channel && dest.ThreadTS == thread {
				return failure.New(failure.Conflict, "this composer already contains a draft", "read `slack-cli drafts get "+d.ID+"` and edit that draft with its version, or choose another destination").WithDetails(map[string]any{"observed": map[string]any{"id": d.ID, "version": d.Version}})
			}
		}
		if !page.HasMore {
			return nil
		}
		if len(page.Drafts) == 0 {
			return failure.New(failure.Remote, "Slack returned an incomplete draft listing", "inspect the destination in Slack before creating a draft")
		}
		boundary := page.Drafts[len(page.Drafts)-1].Version
		if seen[boundary] || (next != "" && store.CompareTS(boundary, next) >= 0) {
			return failure.New(failure.Remote, "Slack returned an incomplete draft listing", "inspect the destination in Slack before creating a draft")
		}
		seen[boundary] = true
		next = boundary
	}
}

func sameDraft(want, got slackapi.Draft, before string, deleted bool) error {
	observed := map[string]any{"id": got.ID, "version": got.Version, "deleted": got.Deleted, "sent": got.Sent, "scheduled_at": got.Scheduled}
	mismatchAt := func(reason string) error { return &mismatch{message: reason, observed: observed} }
	if deleted {
		if !got.Deleted || got.Sent {
			return mismatchAt("the draft is not deleted")
		}
		return nil
	}
	if !got.Active() || got.Scheduled != want.Scheduled || got.FromComposer != want.FromComposer {
		return mismatchAt("the draft's status changed in Slack")
	}
	if before != "" && store.CompareTS(got.Version, before) <= 0 {
		return mismatchAt("Slack did not confirm a newer version of the draft")
	}
	if !sameDraftBlocks(want.Blocks, got.Blocks) {
		return mismatchAt("the draft content differs")
	}
	a, err := want.Destination()
	if err != nil {
		return err
	}
	b, err := got.Destination()
	if err != nil {
		return err
	}
	if a.Channel != "" {
		a.Users = nil
	}
	if b.Channel != "" {
		b.Users = nil
	}
	if a.Channel != b.Channel || a.ThreadTS != b.ThreadTS || a.Broadcast != b.Broadcast || !slices.Equal(a.Users, b.Users) {
		return mismatchAt("the draft destination differs")
	}
	if !slices.Equal(want.FileIDs, got.FileIDs) {
		return mismatchAt("the draft file references differ")
	}
	for _, pair := range [][2]json.RawMessage{{want.Attachments, got.Attachments}, {want.Unfurl, got.Unfurl}, {want.FilePermissions, got.FilePermissions}} {
		if len(pair[0]) > 0 && string(pair[0]) != "null" && !sameJSON(pair[0], pair[1]) {
			return mismatchAt("the draft changed in Slack")
		}
	}
	if want.Stashed != got.Stashed {
		return mismatchAt("the draft changed in Slack")
	}
	return nil
}

func sameDraftBlocks(a, b json.RawMessage) bool {
	clean := func(raw json.RawMessage) (json.RawMessage, error) {
		var value any
		if err := json.Unmarshal(raw, &value); err != nil {
			return nil, err
		}
		var strip func(any)
		strip = func(v any) {
			switch node := v.(type) {
			case map[string]any:
				delete(node, "block_id")
				for _, child := range node {
					strip(child)
				}
			case []any:
				for _, child := range node {
					strip(child)
				}
			}
		}
		strip(value)
		return json.Marshal(value)
	}
	x, err := clean(a)
	if err != nil {
		return false
	}
	y, err := clean(b)
	return err == nil && sameJSON(x, y)
}
