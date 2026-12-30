package fakeslack

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"sync"
)

// Workspace is a synthetic workspace served over the bootstrap, list,
// history, and replies methods. History honors latest, oldest, inclusive,
// limit, and cursor like Slack, newest first; replies come oldest first
// after their parent.
type Workspace struct {
	TeamID string
	UserID string // the session's user
	Plan   string

	mu       sync.Mutex
	convs    []*simConv
	users    []string
	unlisted []string
	clock    int64 // last ts handed out, in microseconds
	files    fileState
	personal personalState
	drafts   map[string]SimDraft
}

// SimConversation describes one conversation of a Workspace.
type SimConversation struct {
	ID      string
	Name    string
	Kind    string   // channel, private, im, mpim
	Member  bool     // ignored for im and mpim, which Slack lists only for members
	Peer    string   // im: the other user
	Members []string // mpim: answered by conversations.members
	Created int64
	// HiddenBefore hides older messages, as a plan limit does; "" hides none.
	HiddenBefore string
	// MembersOnly refuses history and replies to a non-member with
	// not_in_channel.
	MembersOnly bool
}

// SimMessage is one message; TS must be unique in its conversation.
type SimMessage struct {
	TS          string
	User        string
	Text        string
	ClientMsgID string
	Blocks      json.RawMessage
	Subtype     string
	Edited      string // ts of the last edit; "" when never edited
	Reactions   []SimReaction
	Files       []SimFile
	// BotID marks a bot post (the message carries bot_id); Attachments are
	// raw Slack attachment objects, such as an alert card.
	BotID       string
	Attachments []map[string]any
}

// Card is an alert-style attachment: a title, text, and fields, as alert
// bots post them.
func Card(title, text string, fields map[string]string) map[string]any {
	card := map[string]any{"title": title, "text": text, "fallback": title, "color": "danger"}
	fs := make([]any, 0, len(fields))
	for _, k := range slices.Sorted(maps.Keys(fields)) {
		fs = append(fs, map[string]any{"title": k, "value": fields[k], "short": true})
	}
	if len(fs) > 0 {
		card["fields"] = fs
	}
	return card
}

// SimReaction is one emoji on a message and the members who added it.
type SimReaction struct {
	Name  string
	Users []string
}

func (m SimMessage) object() map[string]any {
	o := map[string]any{"type": "message", "ts": m.TS, "user": m.User, "text": m.Text}
	for key, value := range map[string]string{"client_msg_id": m.ClientMsgID, "subtype": m.Subtype} {
		if value != "" {
			o[key] = value
		}
	}
	if len(m.Blocks) > 0 {
		o["blocks"] = m.Blocks
	}
	if m.Edited != "" {
		o["edited"] = map[string]any{"user": m.User, "ts": m.Edited}
	}
	if len(m.Reactions) > 0 {
		rs := make([]any, len(m.Reactions))
		for i, r := range m.Reactions {
			rs[i] = map[string]any{"name": r.Name, "users": r.Users, "count": len(r.Users)}
		}
		o["reactions"] = rs
	}
	if len(m.Files) > 0 {
		fs := make([]any, len(m.Files))
		for i, f := range m.Files {
			fs[i] = f.object()
		}
		o["files"] = fs
	}
	if m.BotID != "" {
		o["bot_id"] = m.BotID
	}
	if len(m.Attachments) > 0 {
		as := make([]any, len(m.Attachments))
		for i, a := range m.Attachments {
			as[i] = a
		}
		o["attachments"] = as
	}
	return o
}

type simConv struct {
	SimConversation
	messages []*simMsg // ascending ts
	left     bool      // im or mpim the session left
}

type simMsg struct {
	SimMessage
	replies []SimMessage // ascending ts
}

// NewWorkspace builds an empty workspace whose session is user on team.
func NewWorkspace(team, user string) *Workspace {
	return &Workspace{TeamID: team, UserID: user, users: []string{user}}
}

// AddUser adds a member users.list returns.
func (w *Workspace) AddUser(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.users = append(w.users, id)
}

// AddUnlistedUser adds a user users.info resolves and users.list omits, like
// a member of another workspace who posts in a shared channel.
func (w *Workspace) AddUnlistedUser(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.unlisted = append(w.unlisted, id)
}

// AddConversation adds a conversation.
func (w *Workspace) AddConversation(c SimConversation) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.convs = append(w.convs, &simConv{SimConversation: c})
}

// Post adds a top-level message.
func (w *Workspace) Post(conv string, m SimMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	c := w.conv(conv)
	c.messages = append(c.messages, &simMsg{SimMessage: m})
	slices.SortFunc(c.messages, func(a, b *simMsg) int { return compareTS(a.TS, b.TS) })
}

// Reply adds a reply to the thread under parent.
func (w *Workspace) Reply(conv, parent string, m SimMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, p := range w.conv(conv).messages {
		if p.TS == parent {
			p.replies = append(p.replies, m)
			slices.SortFunc(p.replies, func(a, b SimMessage) int { return compareTS(a.TS, b.TS) })
			return
		}
	}
	panic("fakeslack: no parent " + parent)
}

// Edit changes a message or reply's text and stamps the edit at edited.
func (w *Workspace) Edit(conv, ts, text, edited string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.each(conv, func(m *SimMessage) bool {
		if m.TS != ts {
			return false
		}
		m.Text, m.Edited = text, edited
		return true
	})
}

// Delete removes a message, its thread with it, or a reply.
func (w *Workspace) Delete(conv, ts string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.deleteLocked(conv, ts)
}

func (w *Workspace) deleteLocked(conv, ts string) {
	c := w.conv(conv)
	c.messages = slices.DeleteFunc(c.messages, func(m *simMsg) bool { return m.TS == ts })
	for _, p := range c.messages {
		p.replies = slices.DeleteFunc(p.replies, func(r SimMessage) bool { return r.TS == ts })
	}
}

// each calls fn on every message and reply of conv until it returns true.
func (w *Workspace) each(conv string, fn func(*SimMessage) bool) {
	for _, p := range w.conv(conv).messages {
		if fn(&p.SimMessage) {
			return
		}
		for i := range p.replies {
			if fn(&p.replies[i]) {
				return
			}
		}
	}
}

// SetMember joins or leaves a channel or private channel.
func (w *Workspace) SetMember(conv string, member bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.conv(conv).Member = member
}

// SetMembersOnly sets whether a non-member is refused the conversation.
func (w *Workspace) SetMembersOnly(conv string, only bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.conv(conv).MembersOnly = only
}

// RemoveConversation deletes a conversation: Slack no longer lists or finds it.
func (w *Workspace) RemoveConversation(conv string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.convs = slices.DeleteFunc(w.convs, func(c *simConv) bool { return c.ID == conv })
}

func (w *Workspace) conv(id string) *simConv {
	for _, c := range w.convs {
		if c.ID == id {
			return c
		}
	}
	panic("fakeslack: no conversation " + id)
}

// ServeWorkspace answers auth.test, client.userBoot, client.counts,
// conversations.list, conversations.history, conversations.replies,
// conversations.members, users.list, users.info, and search.messages from w.
func (s *Server) ServeWorkspace(w *Workspace) {
	w.serveSearch(s)
	s.Handle("auth.test", w.locked(func(Request) any {
		return map[string]any{"ok": true, "team_id": w.TeamID, "user_id": w.UserID, "team": "Sim", "user": "sim"}
	}))
	s.Handle("client.userBoot", w.locked(func(Request) any {
		return map[string]any{"ok": true, "self": map[string]any{"id": w.UserID}, "team": map[string]any{"id": w.TeamID, "plan": w.Plan}}
	}))
	s.Handle("client.counts", w.locked(w.counts))
	s.Handle("conversations.list", w.locked(w.list))
	s.Handle("conversations.history", w.locked(w.history))
	s.Handle("conversations.replies", w.locked(w.replies))
	s.Handle("conversations.members", w.locked(func(r Request) any {
		for _, c := range w.convs {
			if c.ID == r.Form.Get("channel") {
				return map[string]any{"ok": true, "members": c.Members, "response_metadata": map[string]any{"next_cursor": ""}}
			}
		}
		return map[string]any{"ok": false, "error": "channel_not_found"}
	}))
	s.Handle("users.list", w.locked(w.usersList))
	s.Handle("users.info", w.locked(func(r Request) any {
		id := r.Form.Get("user")
		if !slices.Contains(w.users, id) && !slices.Contains(w.unlisted, id) {
			return map[string]any{"ok": false, "error": "user_not_found"}
		}
		return map[string]any{"ok": true, "user": map[string]any{"id": id, "name": "name-" + id}}
	}))
}

func (w *Workspace) locked(fn func(Request) any) Handler {
	return func(r Request) (int, []byte) {
		w.mu.Lock()
		reply := fn(r)
		w.mu.Unlock()
		b, err := json.Marshal(reply)
		if err != nil {
			panic(err)
		}
		return http.StatusOK, b
	}
}

func (w *Workspace) counts(Request) any {
	out := map[string][]map[string]any{"channels": {}, "ims": {}, "mpims": {}}
	for _, c := range w.convs {
		if !c.member() {
			continue
		}
		latest := "0000000000.000000"
		if n := len(c.messages); n > 0 {
			latest = c.messages[n-1].TS
		}
		key := map[string]string{"im": "ims", "mpim": "mpims"}[c.Kind]
		if key == "" {
			key = "channels"
		}
		last, ok := w.personal.marks[c.ID]
		if !ok {
			last = "0000000000.000000"
		}
		out[key] = append(out[key], map[string]any{"id": c.ID, "latest": latest, "last_read": last})
	}
	return map[string]any{"ok": true, "channels": out["channels"], "ims": out["ims"], "mpims": out["mpims"]}
}

func (c *simConv) member() bool {
	return c.Member || ((c.Kind == "im" || c.Kind == "mpim") && !c.left)
}

func (w *Workspace) list(r Request) any {
	var objs []any
	for _, c := range w.convs {
		if c.visible() {
			objs = append(objs, c.object())
		}
	}
	page, next := pageOf(objs, r)
	return map[string]any{"ok": true, "channels": page, "response_metadata": map[string]any{"next_cursor": next}}
}

// visible reports whether Slack shows the conversation to the session.
func (c *simConv) visible() bool { return c.Kind == "channel" || c.member() }

func (c *simConv) object() map[string]any {
	o := map[string]any{"id": c.ID, "created": c.Created, "is_archived": false}
	switch c.Kind {
	case "im":
		o["is_im"], o["user"] = true, c.Peer
	case "mpim":
		o["is_mpim"], o["is_group"], o["is_private"], o["name"] = true, true, true, c.Name
	default:
		o["is_channel"], o["is_private"], o["is_member"], o["name"] = true, c.Kind == "private", c.Member, c.Name
		o["topic"] = map[string]any{"value": "topic of " + c.Name}
		o["purpose"] = map[string]any{"value": "purpose of " + c.Name}
	}
	return o
}

func (w *Workspace) usersList(r Request) any {
	objs := make([]any, len(w.users))
	for i, id := range w.users {
		objs[i] = map[string]any{"id": id, "name": "name-" + id}
	}
	page, next := pageOf(objs, r)
	return map[string]any{"ok": true, "members": page, "response_metadata": map[string]any{"next_cursor": next}}
}

func (w *Workspace) find(id string) *simConv {
	for _, c := range w.convs {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// readable finds the request's conversation, or the error Slack answers.
func (w *Workspace) readable(r Request) (*simConv, any) {
	c := w.find(r.Form.Get("channel"))
	switch {
	case c == nil:
		return nil, map[string]any{"ok": false, "error": "channel_not_found"}
	case c.MembersOnly && !c.member():
		return nil, map[string]any{"ok": false, "error": "not_in_channel"}
	}
	return c, nil
}

func (w *Workspace) history(r Request) any {
	c, refused := w.readable(r)
	if refused != nil {
		return refused
	}
	inclusive := r.Form.Get("inclusive") == "true"
	latest, oldest := r.Form.Get("latest"), r.Form.Get("oldest")
	var objs []any
	for i := len(c.messages) - 1; i >= 0; i-- {
		m := c.messages[i]
		if !inRange(m.TS, oldest, latest, inclusive) || (c.HiddenBefore != "" && compareTS(m.TS, c.HiddenBefore) < 0) {
			continue
		}
		objs = append(objs, m.object())
	}
	page, next := pageOf(objs, r)
	return map[string]any{
		"ok": true, "messages": page, "has_more": next != "",
		"response_metadata": map[string]any{"next_cursor": next},
	}
}

func (w *Workspace) replies(r Request) any {
	c, refused := w.readable(r)
	if refused != nil {
		return refused
	}
	ts, oldest, latest := r.Form.Get("ts"), r.Form.Get("oldest"), r.Form.Get("latest")
	inclusive := r.Form.Get("inclusive") == "true"
	for _, p := range c.messages {
		// Slack answers the whole thread for the ts of any message in it.
		if p.TS != ts && !slices.ContainsFunc(p.replies, func(m SimMessage) bool { return m.TS == ts }) {
			continue
		}
		var objs []any
		if inRange(p.TS, oldest, latest, inclusive) {
			o := p.object()
			if last, ok := w.personal.threadMarks[[2]string{c.ID, p.TS}]; ok {
				o["last_read"], o["subscribed"] = last, true
			}
			objs = append(objs, o)
		}
		for _, rep := range p.replies {
			if inRange(rep.TS, oldest, latest, inclusive) {
				o := rep.object()
				o["thread_ts"] = p.TS
				objs = append(objs, o)
			}
		}
		page, next := pageOf(objs, r)
		return map[string]any{
			"ok": true, "messages": page, "has_more": next != "",
			"response_metadata": map[string]any{"next_cursor": next},
		}
	}
	return map[string]any{"ok": false, "error": "thread_not_found"}
}

func (m *simMsg) object() map[string]any {
	o := m.SimMessage.object()
	if n := len(m.replies); n > 0 {
		o["thread_ts"], o["reply_count"], o["latest_reply"] = m.TS, n, m.replies[n-1].TS
	}
	return o
}

func inRange(ts, oldest, latest string, inclusive bool) bool {
	if oldest != "" {
		if c := compareTS(ts, oldest); c < 0 || (c == 0 && !inclusive) {
			return false
		}
	}
	if latest != "" {
		if c := compareTS(ts, latest); c > 0 || (c == 0 && !inclusive) {
			return false
		}
	}
	return true
}

// pageOf cuts objs at the request's cursor (an offset) and limit.
func pageOf(objs []any, r Request) (page []any, next string) {
	start, _ := strconv.Atoi(r.Form.Get("cursor"))
	limit, err := strconv.Atoi(r.Form.Get("limit"))
	if err != nil || limit <= 0 {
		limit = 100
	}
	start = min(start, len(objs))
	end := min(start+limit, len(objs))
	if end < len(objs) {
		next = strconv.Itoa(end)
	}
	page = objs[start:end]
	if page == nil {
		page = []any{}
	}
	return page, next
}

// compareTS orders "seconds.micros" timestamps of equal width.
func compareTS(a, b string) int {
	fa, _ := strconv.ParseFloat(a, 64)
	fb, _ := strconv.ParseFloat(b, 64)
	switch {
	case a == b:
		return 0
	case fa < fb || (fa == fb && a < b):
		return -1
	default:
		return 1
	}
}
