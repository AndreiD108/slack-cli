package apply

import (
	"bytes"
	"encoding/json"
	"fmt"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// channelRef is an event's channel field: an id, or a conversation object
// in the *_joined, *_created, and *_rename events.
type channelRef struct {
	ID  string
	Obj *slackapi.Conversation
}

func (c *channelRef) UnmarshalJSON(b []byte) error {
	if bytes.HasPrefix(bytes.TrimSpace(b), []byte("{")) {
		c.Obj = &slackapi.Conversation{}
		if err := json.Unmarshal(b, c.Obj); err != nil {
			return err
		}
		c.ID = c.Obj.ID
		return nil
	}
	return json.Unmarshal(b, &c.ID)
}

// conversationEvent is the shape every conversation and membership event
// shares.
type conversationEvent struct {
	Channel channelRef `json:"channel"`
	User    string     `json:"user"`
}

// conversationHandler applies one decoded conversation event.
type conversationHandler func(env Env, e conversationEvent) (Result, error)

func registerConversations(r *Registry) {
	joined := func(env Env, e conversationEvent) (Result, error) { return setJoined(env, e, true) }
	left := func(env Env, e conversationEvent) (Result, error) { return setJoined(env, e, false) }
	archived := func(on bool) conversationHandler {
		return func(env Env, e conversationEvent) (Result, error) {
			return edit(env, e, func(c *store.Conversation) { c.Archived = on })
		}
	}
	renamed := func(env Env, e conversationEvent) (Result, error) {
		if e.Channel.Obj == nil {
			return Result{}, nil
		}
		return edit(env, e, func(c *store.Conversation) { c.Name = e.Channel.Obj.Name })
	}
	for kind, h := range map[string]conversationHandler{
		"member_joined_channel": memberJoined,
		"member_left_channel":   memberLeft,
		"channel_joined":        joined,
		"group_joined":          joined,
		"mpim_joined":           joined,
		"channel_left":          left,
		"group_left":            left,
		"channel_created":       created,
		"channel_rename":        renamed,
		"group_rename":          renamed,
		"channel_archive":       archived(true),
		"group_archive":         archived(true),
		"channel_unarchive":     archived(false),
		"group_unarchive":       archived(false),
		"im_created":            imOpen,
		"im_open":               imOpen,
		"mpim_open":             joined,
		"group_open":            joined,
	} {
		r.Register(kind, decoded(kind, h))
	}
}

// decoded decodes the shared conversation event shape for h and publishes
// the event when h changed nothing in the store but the change is still news
// (another member joining, for example).
func decoded(kind string, h conversationHandler) Handler {
	return func(env Env, ev Event) (Result, error) {
		var e conversationEvent
		if err := json.Unmarshal(ev.Raw, &e); err != nil {
			return Result{}, fmt.Errorf("decode %s event: %w", kind, err)
		}
		if e.Channel.ID == "" {
			return Result{}, nil
		}
		res, err := h(env, e)
		if err != nil || res.Unknown != "" {
			return res, err
		}
		return events(published(kind, e.Channel.ID, "", "", ev.Raw)), nil
	}
}

// memberJoined records the login's own join; another member's join changes
// nothing stored.
func memberJoined(env Env, e conversationEvent) (Result, error) {
	if e.User != env.Self {
		return Result{}, nil
	}
	return setJoined(env, e, true)
}

func memberLeft(env Env, e conversationEvent) (Result, error) {
	if e.User != env.Self {
		return Result{}, nil
	}
	return setJoined(env, e, false)
}

// setJoined records the login's membership. A conversation object in the
// event is stored as well; an id the store does not know is left for the
// conversations listing.
func setJoined(env Env, e conversationEvent, joined bool) (Result, error) {
	if obj := e.Channel.Obj; obj != nil {
		c := Conversation(obj)
		stored, ok, err := known(env, c.ID)
		if err != nil {
			return Result{}, err
		}
		if ok {
			c.Kind, c.DMUserID = stored.Kind, stored.DMUserID
			if obj.Name == "" {
				c = stored
			}
		}
		c.Joined = joined
		return Result{}, env.Tx.UpsertConversation(c)
	}
	if _, ok, err := known(env, e.Channel.ID); err != nil || !ok {
		return Result{Unknown: e.Channel.ID}, err
	}
	_, err := env.Tx.SetMembership(e.Channel.ID, joined)
	return Result{}, err
}

// created stores a new public channel as unjoined; the creator's own join
// arrives as its own event.
func created(env Env, e conversationEvent) (Result, error) {
	if e.Channel.Obj == nil {
		return Result{Unknown: e.Channel.ID}, nil
	}
	if _, ok, err := known(env, e.Channel.ID); err != nil || ok {
		return Result{}, err
	}
	c := Conversation(e.Channel.Obj)
	c.Joined = false
	return Result{}, env.Tx.UpsertConversation(c)
}

// edit changes a stored conversation, keeping its membership.
func edit(env Env, e conversationEvent, change func(*store.Conversation)) (Result, error) {
	c, ok, err := known(env, e.Channel.ID)
	if err != nil || !ok {
		return Result{Unknown: e.Channel.ID}, err
	}
	change(&c)
	return Result{}, env.Tx.UpsertConversation(c)
}

// imOpen records an opened DM; the event names the peer, so an unknown DM
// is stored directly.
func imOpen(env Env, e conversationEvent) (Result, error) {
	c, ok, err := known(env, e.Channel.ID)
	if err != nil {
		return Result{}, err
	}
	if !ok {
		c = store.Conversation{ID: e.Channel.ID, Kind: store.KindDM, DMUserID: e.User}
		if obj := e.Channel.Obj; obj != nil {
			c.Created, c.Raw = obj.Created, obj.Raw
			if obj.User != "" {
				c.DMUserID = obj.User
			}
		}
	}
	c.Joined = true
	return Result{}, env.Tx.UpsertConversation(c)
}
