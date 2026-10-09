package apply

import (
	"encoding/json"
	"errors"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/bus"
	"github.com/AndreiD108/slack-cli/internal/coverage"
	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Reaction and user event kinds.
const (
	KindReactionAdded   = "reaction_added"
	KindReactionRemoved = "reaction_removed"
	KindUserChange      = "user_change"
	KindTeamJoin        = "team_join"
)

// Slack returns a registry with a handler for every Slack event kind the
// store records.
func Slack() *Registry {
	r := NewRegistry()
	r.Register(KindMessage, newMessage)
	r.Register(KindMessageChanged, changedMessage)
	r.Register(KindMessageDeleted, deletedMessage)
	r.Register(KindMessageReplied, repliedMessage)
	r.Register(KindReactionAdded, func(env Env, ev Event) (Result, error) { return reaction(env, ev, true) })
	r.Register(KindReactionRemoved, func(env Env, ev Event) (Result, error) { return reaction(env, ev, false) })
	r.Register(KindUserChange, userChange)
	r.Register(KindTeamJoin, userChange)
	registerConversations(r)
	return r
}

// reaction adds or removes one member's reaction on a stored message;
// reactions on files are not stored.
func reaction(env Env, ev Event, added bool) (Result, error) {
	var e struct {
		User     string `json:"user"`
		Reaction string `json:"reaction"`
		Item     struct {
			Type    string `json:"type"`
			Channel string `json:"channel"`
			TS      string `json:"ts"`
		} `json:"item"`
	}
	if err := json.Unmarshal(ev.Raw, &e); err != nil {
		return Result{}, fmt.Errorf("decode %s event: %w", ev.Kind, err)
	}
	if e.Item.Type != "message" {
		return Result{}, nil
	}
	stored, res, ok, err := target(env, e.Item.Channel, e.Item.TS)
	if err != nil || !ok {
		return res, err
	}
	write := env.Tx.RemoveReaction
	if added {
		write = env.Tx.AddReaction
	}
	changed, err := write(e.Item.Channel, e.Item.TS, e.Reaction, e.User)
	if err != nil || !changed {
		return Result{}, err
	}
	return events(published(ev.Kind, e.Item.Channel, thread(&stored), e.Item.TS, ev.Raw)), nil
}

// userChange stores a changed or new member.
func userChange(env Env, ev Event) (Result, error) {
	var e struct {
		User slackapi.User `json:"user"`
	}
	if err := json.Unmarshal(ev.Raw, &e); err != nil {
		return Result{}, fmt.Errorf("decode %s event: %w", ev.Kind, err)
	}
	if e.User.ID == "" {
		return Result{}, nil
	}
	if err := env.Tx.UpsertUser(User(&e.User)); err != nil {
		return Result{}, err
	}
	return events(bus.Event{Kind: ev.Kind, Payload: ev.Raw}), nil
}

// known reads a conversation; ok is false when the store does not hold it.
func known(env Env, id string) (store.Conversation, bool, error) {
	c, err := env.Tx.Conversation(id)
	if errors.Is(err, store.ErrNotFound) {
		return c, false, nil
	}
	return c, err == nil, err
}

// openGap records that conversation may miss changes from from onward, for
// reconciliation to repair. Nothing is recorded where hydration will still
// fetch from: an unjoined conversation or one whose coverage does not reach
// back to from.
func openGap(env Env, conversation, from string) error {
	c, ok, err := known(env, conversation)
	if err != nil || !ok || !c.Joined {
		return err
	}
	tx := env.Tx
	row, ok, err := coverage.Get(tx.Context(), tx.SQL(), tx.Team(), conversation)
	if err != nil || !ok || row.OldestTS == "" || store.CompareTS(from, row.OldestTS) < 0 {
		return err
	}
	if _, err := coverage.OpenGap(tx.Context(), tx.SQL(), tx.Team(), conversation, coverage.ReasonUnknownMessage, from, tx.Now()); err != nil {
		return err
	}
	tx.MarkCoverage()
	return nil
}

func events(e ...bus.Event) Result { return Result{Events: e} }
