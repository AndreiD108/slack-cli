package personal

import (
	"encoding/json"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/apply"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

func decode(ev apply.Event, out any) error {
	if err := json.Unmarshal(ev.Raw, out); err != nil {
		return fmt.Errorf("decode %s event: %w", ev.Kind, err)
	}
	return nil
}

// savedEvent stores, updates, or removes one Later item.
func savedEvent(env apply.Env, ev apply.Event) (apply.Result, error) {
	var e struct {
		Saved slackapi.SavedItem `json:"saved"`
	}
	if err := decode(ev, &e); err != nil {
		return apply.Result{}, err
	}
	it := SavedItem(&e.Saved)
	if it.ItemType == "" || it.ItemID == "" {
		return apply.Result{}, nil
	}
	if ev.Kind == KindSavedDeleted {
		return apply.Result{}, env.Tx.DeleteSaved(it.Key(), it.DateUpdated)
	}
	return apply.Result{}, env.Tx.UpsertSaved(it)
}

// marked moves a conversation's read marker, forward or back.
func marked(env apply.Env, ev apply.Event) (apply.Result, error) {
	var e struct {
		Channel string `json:"channel"`
		TS      string `json:"ts"`
	}
	if err := decode(ev, &e); err != nil || e.Channel == "" || e.TS == "" {
		return apply.Result{}, err
	}
	return apply.Result{}, env.Tx.SetReadMarker(e.Channel, "", e.TS)
}

// threadMarked moves a thread's read marker.
func threadMarked(env apply.Env, ev apply.Event) (apply.Result, error) {
	var e struct {
		Subscription struct {
			Channel  string `json:"channel"`
			ThreadTS string `json:"thread_ts"`
			LastRead string `json:"last_read"`
		} `json:"subscription"`
	}
	if err := decode(ev, &e); err != nil {
		return apply.Result{}, err
	}
	s := e.Subscription
	if s.Channel == "" || s.ThreadTS == "" || s.LastRead == "" {
		return apply.Result{}, nil
	}
	return apply.Result{}, env.Tx.SetReadMarker(s.Channel, s.ThreadTS, s.LastRead)
}

// sectionUpserted stores a section's own fields. Slack sends only the
// changed section, so the store relinks its neighbors.
func sectionUpserted(env apply.Env, ev apply.Event) (apply.Result, error) {
	var e struct {
		ID         string  `json:"channel_section_id"`
		Type       string  `json:"channel_section_type"`
		Name       string  `json:"name"`
		Emoji      string  `json:"emoji"`
		Next       *string `json:"next_channel_section_id"`
		LastUpdate int64   `json:"last_update"`
	}
	if err := decode(ev, &e); err != nil || e.ID == "" {
		return apply.Result{}, err
	}
	s := store.Section{ID: e.ID, Name: e.Name, Type: e.Type, Emoji: e.Emoji, LastUpdated: e.LastUpdate}
	if e.Next != nil {
		s.NextID = *e.Next
	}
	return apply.Result{}, env.Tx.UpsertSection(s)
}

func sectionDeleted(env apply.Env, ev apply.Event) (apply.Result, error) {
	var e struct {
		ID string `json:"channel_section_id"`
	}
	if err := decode(ev, &e); err != nil || e.ID == "" {
		return apply.Result{}, err
	}
	return apply.Result{}, env.Tx.DeleteSection(e.ID)
}

// sectionChannels moves conversations into or out of a section. A section
// the store lacks is still written and asks for a refresh to learn it.
func sectionChannels(env apply.Env, ev apply.Event, insert bool) (apply.Result, error) {
	var e struct {
		ID       string   `json:"channel_section_id"`
		Channels []string `json:"channel_ids"`
	}
	if err := decode(ev, &e); err != nil || e.ID == "" {
		return apply.Result{}, err
	}
	known, err := env.Tx.HasSection(e.ID)
	if err != nil {
		return apply.Result{}, err
	}
	write := env.Tx.RemoveSectionChannels
	if insert {
		write = env.Tx.AddSectionChannels
	}
	return apply.Result{Refresh: !known}, write(e.ID, e.Channels)
}
