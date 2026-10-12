package personal

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store/userstate"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// DraftRefreshInterval is the delay between completed draft polls.
const DraftRefreshInterval = 30 * time.Second

// KindDraftObserved applies a checked local write without publishing a bus event.
const KindDraftObserved = "draft_observed"

type draftObservation struct {
	Draft      json.RawMessage       `json:"draft"`
	Files      []slackapi.FileObject `json:"files"`
	ObservedAt time.Time             `json:"observed_at"`
}

// DraftEvent retains the original read time through deferred local application.
func DraftEvent(reply slackapi.DraftReply, observed time.Time) (apply.Event, error) {
	raw := reply.Draft.Raw
	if len(raw) == 0 {
		var err error
		raw, err = json.Marshal(reply.Draft)
		if err != nil {
			return apply.Event{}, err
		}
	}
	body, err := json.Marshal(draftObservation{Draft: raw, Files: reply.Files, ObservedAt: observed})
	return apply.Event{Kind: KindDraftObserved, Raw: body}, err
}

// DraftRow validates ownership and keeps only the draft's referenced file metadata.
func DraftRow(d slackapi.Draft, files []slackapi.FileObject, team, user string, observed time.Time) (userstate.Draft, error) {
	if d.ID == "" || d.TeamID != team || d.UserID != user {
		return userstate.Draft{}, fmt.Errorf("draft identity does not match the selected login")
	}
	if _, err := slackapi.DraftSuccessor(d.Version); err != nil {
		return userstate.Draft{}, err
	}
	if d.Active() {
		if _, err := d.Destination(); err != nil {
			return userstate.Draft{}, err
		}
	}
	byID := map[string]slackapi.FileObject{}
	for _, file := range files {
		byID[file.ID] = file
	}
	attached := make([]slackapi.FileObject, 0, len(d.FileIDs))
	for _, id := range d.FileIDs {
		file, ok := byID[id]
		if !ok {
			file.ID = id
		}
		attached = append(attached, file)
	}
	metadata, err := json.Marshal(attached)
	if err != nil {
		return userstate.Draft{}, err
	}
	raw := d.Raw
	if len(raw) == 0 {
		raw, err = json.Marshal(d)
		if err != nil {
			return userstate.Draft{}, err
		}
	}
	return userstate.Draft{ID: d.ID, UserID: user, Version: d.Version, ObservedAt: observed, Present: d.Active(), Deleted: d.Deleted, Sent: d.Sent, Raw: raw, Files: metadata}, nil
}

func draftObserved(env apply.Env, ev apply.Event) (apply.Result, error) {
	var observation draftObservation
	if err := decode(ev, &observation); err != nil {
		return apply.Result{}, err
	}
	if observation.ObservedAt.IsZero() {
		return apply.Result{}, fmt.Errorf("draft observation has no read timestamp")
	}
	var d slackapi.Draft
	if err := json.Unmarshal(observation.Draft, &d); err != nil {
		return apply.Result{}, err
	}
	row, err := DraftRow(d, observation.Files, env.Tx.Team(), env.Self, observation.ObservedAt)
	if err != nil {
		return apply.Result{}, err
	}
	return apply.Result{}, userstate.UpsertDraft(env.Tx, row)
}

func draftChanged(env apply.Env, ev apply.Event) (apply.Result, error) {
	var who struct {
		User string `json:"user_id"`
	}
	if err := decode(ev, &who); err != nil {
		return apply.Result{}, err
	}
	if who.User != "" && who.User != env.Self {
		return apply.Result{}, nil
	}
	return apply.Result{Refresh: true}, userstate.DraftsChanged(env.Tx, env.Self)
}
