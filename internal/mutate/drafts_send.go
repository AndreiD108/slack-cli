package mutate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/attempts"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/normalize"
	"github.com/AndreiD108/slack-cli/internal/personal"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// SendDraft publishes the inspected draft once, including scheduled drafts.
func (m *Mutator) SendDraft(ctx context.Context, l Login, req wire.DraftTarget) (any, error) {
	if err := checkDraftTarget(req.ID, req.Version); err != nil {
		return nil, err
	}
	var source slackapi.Draft
	var dest slackapi.DraftDestination
	var opened *apply.Event
	var clientID, ts string
	return m.run(ctx, l, req.AttemptID, operation{
		name: wire.OpDraftSend, target: req, verify: draftVerify(req.AttemptID),
		send: func(ctx context.Context) (any, error) {
			before, err := activeDraft(ctx, l, req.ID, req.Version, true)
			if err != nil {
				return nil, err
			}
			source = before.Draft
			dest, err = source.Destination()
			if err != nil {
				return nil, err
			}
			if dest.Channel == "" {
				conv, err := l.Slack.OpenConversation(ctx, dest.Users)
				if err != nil {
					return nil, err
				}
				dest.Channel = conv.ID
				ev := map[string]any{"type": "mpim_open", "channel": conv.Raw}
				if conv.IsIM {
					ev["type"], ev["user"] = "im_open", conv.User
				}
				raw, err := slackEvent(ev)
				if err != nil {
					return nil, err
				}
				opened = &apply.Event{Kind: ev["type"].(string), Raw: raw}
				if _, err := activeDraft(ctx, l, req.ID, req.Version, true); err != nil {
					return nil, err
				}
			}
			clientID = draftUUID()
			snapshot, err := json.Marshal(struct {
				Draft       slackapi.Draft            `json:"draft"`
				ClientID    string                    `json:"publication_client_msg_id"`
				Destination slackapi.DraftDestination `json:"publication_destination"`
			}{source, clientID, dest})
			if err != nil {
				return nil, err
			}
			if err := m.Store.Write(ctx, func(tx *store.Tx) error { return attempts.SetAttemptSnapshot(tx, req.AttemptID, snapshot) }); err != nil {
				return nil, err
			}
			ts, err = l.Slack.PublishDraft(ctx, source, dest, clientID, normalize.FlattenBlocks(source.Blocks))
			return okSummary(map[string]any{"draft_id": req.ID, "channel": dest.Channel, "ts": ts, "client_msg_id": clientID}), err
		},
		check: func(ctx context.Context) (any, []apply.Event, error) {
			if ts == "" {
				return nil, nil, fmt.Errorf("slack accepted publication without a message timestamp")
			}
			msg, found, err := locate(ctx, l.Slack, dest.Channel, ts, dest.ThreadTS, true)
			if err != nil {
				return nil, nil, err
			}
			if err := sameDraftMessage(source, dest, clientID, l.UserID, msg, found); err != nil {
				return nil, nil, err
			}
			ev, err := messageEvent(dest.Channel, msg)
			if err != nil {
				return nil, nil, err
			}
			events := []apply.Event{}
			if opened != nil {
				events = append(events, *opened)
			}
			events = append(events, ev)
			reply := wire.DraftSent{AttemptID: req.AttemptID, ID: req.ID, State: "sent", Conversation: dest.Channel, TS: ts, CleanupPending: true}
			observed := time.Now()
			got, err := l.Slack.DraftInfo(ctx, req.ID)
			if err == nil && draftIdentity(l, req.ID, got.Draft) == nil {
				if draftEvent, err := personal.DraftEvent(got, observed); err == nil {
					events = append(events, draftEvent)
					reply.CleanupPending = !got.Draft.Sent || got.Draft.Deleted
				}
			}
			return reply, events, nil
		},
	})
}

func sameDraftMessage(source slackapi.Draft, dest slackapi.DraftDestination, clientID, user string, msg slackapi.Message, found bool) error {
	if err := sameMessage(msg, found, user, ""); err != nil {
		return err
	}
	var native struct {
		ClientID string                `json:"client_msg_id"`
		Blocks   json.RawMessage       `json:"blocks"`
		Files    []slackapi.FileObject `json:"files"`
	}
	if err := json.Unmarshal(msg.Raw, &native); err != nil {
		return err
	}
	ids := make([]string, len(native.Files))
	for i, file := range native.Files {
		ids[i] = file.ID
	}
	slices.Sort(ids)
	wantIDs := slices.Clone(source.FileIDs)
	slices.Sort(wantIDs)
	if native.ClientID != clientID || !sameDraftBlocks(source.Blocks, native.Blocks) ||
		!slices.Equal(ids, wantIDs) || (dest.ThreadTS != "" && msg.ThreadTS != dest.ThreadTS) ||
		(dest.ThreadTS == "" && msg.ThreadTS != "" && msg.ThreadTS != msg.TS) ||
		(dest.Broadcast != (msg.Subtype == "thread_broadcast")) {
		return &mismatch{message: "published draft content or identity differs", observed: map[string]any{"ts": msg.TS, "client_msg_id": native.ClientID, "thread_ts": msg.ThreadTS, "files": ids}}
	}
	return nil
}
