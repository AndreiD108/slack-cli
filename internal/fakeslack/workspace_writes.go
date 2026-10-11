package fakeslack

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// aliases maps emoji aliases to the canonical name Slack stores.
var aliases = map[string]string{"thumbsup": "+1", "thumbsdown": "-1"}

var escapes = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// ServeWrites answers chat.postMessage, chat.update, chat.delete,
// reactions.add, reactions.remove, reactions.get, conversations.open,
// conversations.join, conversations.leave, and conversations.info from w, as
// the session's user.
func (s *Server) ServeWrites(w *Workspace) {
	s.Handle("chat.postMessage", w.locked(w.post))
	s.Handle("chat.update", w.locked(w.update))
	s.Handle("chat.delete", w.locked(func(r Request) any {
		m, refused := w.own(r, r.Form.Get("ts"), "cant_delete_message")
		if refused != nil {
			return refused
		}
		w.deleteLocked(r.Form.Get("channel"), m.TS)
		return map[string]any{"ok": true, "channel": r.Form.Get("channel"), "ts": m.TS}
	}))
	s.Handle("reactions.add", w.locked(func(r Request) any { return w.react(r, true) }))
	s.Handle("reactions.remove", w.locked(func(r Request) any { return w.react(r, false) }))
	s.Handle("reactions.get", w.locked(func(r Request) any {
		m, refused := w.message(r, r.Form.Get("timestamp"))
		if refused != nil {
			return refused
		}
		return map[string]any{"ok": true, "type": "message", "channel": r.Form.Get("channel"), "message": m.object()}
	}))
	s.Handle("conversations.open", w.locked(w.open))
	s.Handle("conversations.join", w.locked(w.join))
	s.Handle("conversations.leave", w.locked(w.leave))
	s.Handle("conversations.info", w.locked(func(r Request) any {
		c := w.find(r.Form.Get("channel"))
		if c == nil || !c.visible() {
			return map[string]any{"ok": false, "error": "channel_not_found"}
		}
		return map[string]any{"ok": true, "channel": c.object()}
	}))
}

// now returns a fresh ts later than every one w handed out.
func (w *Workspace) now() string {
	t := max(time.Now().UnixMicro(), w.clock+1)
	w.clock = t
	return fmt.Sprintf("%d.%06d", t/1_000_000, t%1_000_000)
}

// writable finds the request's conversation if the session may post in it.
func (w *Workspace) writable(r Request) (*simConv, any) {
	c := w.find(r.Form.Get("channel"))
	switch {
	case c == nil || !c.visible():
		return nil, map[string]any{"ok": false, "error": "channel_not_found"}
	case !c.member():
		return nil, map[string]any{"ok": false, "error": "not_in_channel"}
	}
	return c, nil
}

func (w *Workspace) post(r Request) any {
	if r.Form.Get("draft_id") != "" && r.Form.Get("_x_app_name") == "client" {
		return w.publishNativeDraft(r)
	}
	c, refused := w.writable(r)
	if refused != nil {
		return refused
	}
	text := r.Form.Get("text")
	if text == "" && r.Form.Get("blocks") == "" {
		return map[string]any{"ok": false, "error": "no_text"}
	}
	m := SimMessage{TS: w.now(), User: w.UserID, Text: escapes.Replace(text)}
	parent := r.Form.Get("thread_ts")
	if parent == "" {
		c.messages = append(c.messages, &simMsg{SimMessage: m})
	} else {
		i := slices.IndexFunc(c.messages, func(p *simMsg) bool { return p.TS == parent })
		if i < 0 {
			return map[string]any{"ok": false, "error": "thread_not_found"}
		}
		c.messages[i].replies = append(c.messages[i].replies, m)
	}
	return map[string]any{"ok": true, "channel": c.ID, "ts": m.TS, "message": m.object()}
}

func (w *Workspace) update(r Request) any {
	m, refused := w.own(r, r.Form.Get("ts"), "cant_update_message")
	if refused != nil {
		return refused
	}
	m.Text, m.Edited = escapes.Replace(r.Form.Get("text")), w.now()
	return map[string]any{"ok": true, "channel": r.Form.Get("channel"), "ts": m.TS, "text": m.Text}
}

// message finds the message or reply at ts in the request's conversation.
func (w *Workspace) message(r Request, ts string) (*SimMessage, any) {
	c, refused := w.readable(r)
	if refused != nil {
		return nil, refused
	}
	var found *SimMessage
	w.each(c.ID, func(m *SimMessage) bool {
		if m.TS == ts {
			found = m
		}
		return found != nil
	})
	if found == nil {
		return nil, map[string]any{"ok": false, "error": "message_not_found"}
	}
	return found, nil
}

// own finds a message the session wrote; another author's is refused with
// code.
func (w *Workspace) own(r Request, ts, code string) (*SimMessage, any) {
	m, refused := w.message(r, ts)
	if refused != nil {
		return nil, refused
	}
	if m.User != w.UserID {
		return nil, map[string]any{"ok": false, "error": code}
	}
	return m, nil
}

func (w *Workspace) react(r Request, add bool) any {
	m, refused := w.message(r, r.Form.Get("timestamp"))
	if refused != nil {
		return refused
	}
	name := r.Form.Get("name")
	if canonical, ok := aliases[name]; ok {
		name = canonical
	}
	i := slices.IndexFunc(m.Reactions, func(x SimReaction) bool { return x.Name == name })
	mine := i >= 0 && slices.Contains(m.Reactions[i].Users, w.UserID)
	switch {
	case add && mine:
		return map[string]any{"ok": false, "error": "already_reacted"}
	case !add && !mine:
		return map[string]any{"ok": false, "error": "no_reaction"}
	case add && i < 0:
		m.Reactions = append(m.Reactions, SimReaction{Name: name, Users: []string{w.UserID}})
	case add:
		m.Reactions[i].Users = append(m.Reactions[i].Users, w.UserID)
	default:
		m.Reactions[i].Users = slices.DeleteFunc(m.Reactions[i].Users, func(u string) bool { return u == w.UserID })
		if len(m.Reactions[i].Users) == 0 {
			m.Reactions = slices.Delete(m.Reactions, i, i+1)
		}
	}
	return map[string]any{"ok": true}
}

// open finds or creates the DM or group DM with the requested users.
func (w *Workspace) open(r Request) any {
	users := strings.Split(r.Form.Get("users"), ",")
	for _, u := range users {
		if !slices.Contains(w.users, u) {
			return map[string]any{"ok": false, "error": "user_not_found"}
		}
	}
	if len(users) == 1 {
		for _, c := range w.convs {
			if c.Kind == "im" && c.Peer == users[0] {
				return map[string]any{"ok": true, "channel": c.object()}
			}
		}
		c := &simConv{SimConversation: SimConversation{ID: fmt.Sprintf("D%07d", len(w.convs)), Kind: "im", Peer: users[0]}}
		w.convs = append(w.convs, c)
		return map[string]any{"ok": true, "channel": c.object()}
	}
	members := append(slices.Clone(users), w.UserID)
	slices.Sort(members)
	for _, c := range w.convs {
		if c.Kind == "mpim" && slices.Equal(c.Members, members) {
			return map[string]any{"ok": true, "channel": c.object()}
		}
	}
	c := &simConv{SimConversation: SimConversation{
		ID: fmt.Sprintf("G%07d", len(w.convs)), Kind: "mpim", Members: members, Name: "mpdm-" + strings.Join(members, "--"),
	}}
	w.convs = append(w.convs, c)
	return map[string]any{"ok": true, "channel": c.object()}
}

func (w *Workspace) join(r Request) any {
	c := w.find(r.Form.Get("channel"))
	switch {
	case c == nil || !c.visible():
		return map[string]any{"ok": false, "error": "channel_not_found"}
	case c.Kind != "channel":
		return map[string]any{"ok": false, "error": "method_not_supported_for_channel_type"}
	case c.Member:
		return map[string]any{"ok": true, "channel": c.object(), "warning": "already_in_channel"}
	}
	c.Member = true
	return map[string]any{"ok": true, "channel": c.object()}
}

func (w *Workspace) leave(r Request) any {
	c := w.find(r.Form.Get("channel"))
	switch {
	case c == nil || !c.visible():
		return map[string]any{"ok": false, "error": "channel_not_found"}
	case c.Kind == "im":
		return map[string]any{"ok": false, "error": "method_not_supported_for_channel_type"}
	case !c.member():
		return map[string]any{"ok": true, "not_in_channel": true}
	}
	if c.Kind == "mpim" {
		c.Members = slices.DeleteFunc(c.Members, func(u string) bool { return u == w.UserID })
		c.left = true
		return map[string]any{"ok": true}
	}
	c.Member = false
	return map[string]any{"ok": true}
}

// React adds user's reaction name to a message or reply.
func (w *Workspace) React(conv, ts, name, user string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.each(conv, func(m *SimMessage) bool {
		if m.TS != ts {
			return false
		}
		for i := range m.Reactions {
			if m.Reactions[i].Name == name {
				m.Reactions[i].Users = append(m.Reactions[i].Users, user)
				return true
			}
		}
		m.Reactions = append(m.Reactions, SimReaction{Name: name, Users: []string{user}})
		return true
	})
}
