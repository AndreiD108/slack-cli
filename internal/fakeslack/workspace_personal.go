package fakeslack

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"
)

// personalState is the session user's Later list, read markers, and sidebar.
type personalState struct {
	saved       []*simSaved
	marks       map[string]string    // conversation → last_read
	threadMarks map[[2]string]string // conversation, thread_ts → last_read
	sections    []*simSection        // sidebar order
	seq         int
}

type simSaved struct {
	Type, ID, TS, State, Text  string
	Created, Due, Done, Update int64
}

type simSection struct {
	ID, Name, Type, Emoji string
	Channels              []string
	Updated               int64
}

// ServePersonal answers saved.*, reminders.add, conversations.mark,
// subscriptions.thread.mark and getView, and users.channelSections.* from w
// as the session's user. Reminders are Later items, as on Slack; the sidebar
// starts with Slack's built-in sections.
func (s *Server) ServePersonal(w *Workspace) {
	s.Handle("saved.list", w.locked(w.savedList))
	s.Handle("saved.add", w.locked(w.savedAdd))
	s.Handle("saved.update", w.locked(w.savedUpdate))
	s.Handle("saved.delete", w.locked(func(r Request) any {
		p := &w.personal
		p.saved = slices.DeleteFunc(p.saved, func(it *simSaved) bool { return it.matches(r) })
		return map[string]any{"ok": true}
	}))
	s.Handle("reminders.add", w.locked(func(r Request) any {
		at, err := strconv.ParseInt(r.Form.Get("time"), 10, 64)
		if err != nil || r.Form.Get("text") == "" {
			return map[string]any{"ok": false, "error": "invalid_arguments"}
		}
		p := &w.personal
		p.seq++
		now := time.Now().Unix()
		p.saved = append(p.saved, &simSaved{
			Type: "reminder", ID: fmt.Sprintf("Sa%04d", p.seq), State: "in_progress", Text: r.Form.Get("text"),
			Created: now, Due: at, Update: now,
		})
		return map[string]any{"ok": true, "reminder": map[string]any{
			"id": fmt.Sprintf("Rm%04d", p.seq), "text": r.Form.Get("text"), "time": at,
		}}
	}))
	s.Handle("conversations.mark", w.locked(func(r Request) any {
		if c := w.find(r.Form.Get("channel")); c == nil || !c.member() {
			return map[string]any{"ok": false, "error": "channel_not_found"}
		}
		w.marks()[r.Form.Get("channel")] = r.Form.Get("ts")
		return map[string]any{"ok": true}
	}))
	s.Handle("subscriptions.thread.mark", w.locked(func(r Request) any {
		ts := r.Form.Get("ts")
		if r.Form.Get("read") == "0" {
			ts = before(ts)
		}
		w.threadMarks()[[2]string{r.Form.Get("channel"), r.Form.Get("thread_ts")}] = ts
		return map[string]any{"ok": true}
	}))
	s.Handle("subscriptions.thread.getView", w.locked(w.threadsView))
	w.serveSections(s)
}

// threadsView pages the subscribed threads (those with a thread mark) by
// latest reply, newest first: current_ts starts the page strictly below that
// latest reply, limit cuts it (default 10), has_more says more follow. Each
// root carries the thread's reply state as conversations.history shows it.
func (w *Workspace) threadsView(r Request) any {
	type view struct {
		root   map[string]any
		latest string
	}
	var views []view
	for k, last := range w.threadMarks() {
		root := map[string]any{"channel": k[0], "thread_ts": k[1], "ts": k[1], "last_read": last, "subscribed": true}
		latest := ""
		if c := w.find(k[0]); c != nil {
			for _, p := range c.messages {
				if p.TS == k[1] && len(p.replies) > 0 {
					latest = p.replies[len(p.replies)-1].TS
					root["reply_count"], root["latest_reply"] = len(p.replies), latest
				}
			}
		}
		if before := r.Form.Get("current_ts"); before != "" && compareTS(latest, before) >= 0 {
			continue
		}
		views = append(views, view{root: root, latest: latest})
	}
	slices.SortFunc(views, func(a, b view) int { return compareTS(b.latest, a.latest) })
	limit, err := strconv.Atoi(r.Form.Get("limit"))
	if err != nil || limit <= 0 {
		limit = 10
	}
	threads := make([]any, 0, limit)
	for _, v := range views[:min(limit, len(views))] {
		threads = append(threads, map[string]any{"root_msg": v.root})
	}
	return map[string]any{"ok": true, "threads": threads, "has_more": len(views) > limit}
}

// SubscribeThread marks the session user subscribed to a thread, read up to
// lastRead, so subscriptions.thread.getView lists it.
func (w *Workspace) SubscribeThread(conv, parent, lastRead string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.threadMarks()[[2]string{conv, parent}] = lastRead
}

func (w *Workspace) marks() map[string]string {
	if w.personal.marks == nil {
		w.personal.marks = map[string]string{}
	}
	return w.personal.marks
}

func (w *Workspace) threadMarks() map[[2]string]string {
	if w.personal.threadMarks == nil {
		w.personal.threadMarks = map[[2]string]string{}
	}
	return w.personal.threadMarks
}

// before is the ts one microsecond earlier, as Slack marks unread.
func before(ts string) string {
	var sec, micro int64
	if _, err := fmt.Sscanf(ts, "%d.%d", &sec, &micro); err != nil {
		return ts
	}
	t := sec*1_000_000 + micro - 1
	return fmt.Sprintf("%d.%06d", t/1_000_000, t%1_000_000)
}

func (it *simSaved) matches(r Request) bool {
	return it.Type == r.Form.Get("item_type") && it.ID == r.Form.Get("item_id") && it.TS == r.Form.Get("ts")
}

func (it *simSaved) object() map[string]any {
	o := map[string]any{
		"item_id": it.ID, "item_type": it.Type, "ts": it.TS, "state": it.State, "is_archived": it.State == "archived",
		"date_created": it.Created, "date_due": it.Due, "date_completed": it.Done, "date_updated": it.Update,
	}
	if it.Text != "" {
		o["description"] = []any{map[string]any{"type": "rich_text", "elements": []any{
			map[string]any{"type": "rich_text_section", "elements": []any{map[string]any{"type": "text", "text": it.Text}}},
		}}}
	}
	return o
}

func (w *Workspace) savedList(r Request) any {
	if n, _ := strconv.Atoi(r.Form.Get("limit")); n > 50 {
		return map[string]any{"ok": false, "error": "invalid_arguments"}
	}
	state := map[string]string{"saved": "in_progress", "": "in_progress", "completed": "completed", "archived": "archived"}[r.Form.Get("filter")]
	var objs []any
	for _, it := range w.personal.saved {
		if it.State == state {
			objs = append(objs, it.object())
		}
	}
	page, next := pageOf(objs, r)
	return map[string]any{"ok": true, "saved_items": page, "response_metadata": map[string]any{"next_cursor": next}}
}

func (w *Workspace) savedAdd(r Request) any {
	if r.Form.Get("item_type") != "message" {
		return map[string]any{"ok": false, "error": "invalid_arguments"}
	}
	r.Form.Set("channel", r.Form.Get("item_id"))
	if _, refused := w.message(r, r.Form.Get("ts")); refused != nil {
		return refused
	}
	for _, it := range w.personal.saved {
		if it.matches(r) {
			return map[string]any{"ok": true, "item": it.object()}
		}
	}
	due, _ := strconv.ParseInt(r.Form.Get("date_due"), 10, 64)
	now := time.Now().Unix()
	it := &simSaved{Type: "message", ID: r.Form.Get("item_id"), TS: r.Form.Get("ts"), State: "in_progress", Created: now, Due: due, Update: now}
	w.personal.saved = append(w.personal.saved, it)
	return map[string]any{"ok": true, "item": it.object()}
}

func (w *Workspace) savedUpdate(r Request) any {
	i := slices.IndexFunc(w.personal.saved, func(it *simSaved) bool { return it.matches(r) })
	if i < 0 {
		return map[string]any{"ok": false, "error": "saved_not_found"}
	}
	it := w.personal.saved[i]
	now := time.Now().Unix()
	switch r.Form.Get("mark") {
	case "completed":
		it.State, it.Done = "completed", now
	case "uncompleted":
		it.State, it.Done = "in_progress", 0
	case "archived":
		it.State = "archived"
	}
	if d := r.Form.Get("date_due"); d != "" {
		it.Due, _ = strconv.ParseInt(d, 10, 64)
	}
	it.Update = now
	return map[string]any{"ok": true, "item": it.object()}
}

func (w *Workspace) sidebar() []*simSection {
	if w.personal.sections == nil {
		for _, t := range []string{"stars", "channels", "direct_messages"} {
			w.personal.sections = append(w.personal.sections, &simSection{ID: "L" + t, Type: t})
		}
	}
	return w.personal.sections
}

func (w *Workspace) section(id string) int {
	return slices.IndexFunc(w.sidebar(), func(s *simSection) bool { return s.ID == id })
}

func (w *Workspace) sectionObject(i int) map[string]any {
	secs := w.sidebar()
	s := secs[i]
	var next any
	if i+1 < len(secs) {
		next = secs[i+1].ID
	}
	return map[string]any{
		"channel_section_id": s.ID, "name": s.Name, "type": s.Type, "emoji": s.Emoji,
		"next_channel_section_id": next, "last_updated": s.Updated,
		"channel_ids_page": map[string]any{"channel_ids": s.Channels, "count": len(s.Channels), "cursor": ""},
	}
}

func (w *Workspace) serveSections(s *Server) {
	notFound := map[string]any{"ok": false, "error": "section_not_found"}
	s.Handle("users.channelSections.list", w.locked(func(Request) any {
		out := make([]any, len(w.sidebar()))
		for i := range out {
			out[i] = w.sectionObject(i)
		}
		return map[string]any{"ok": true, "channel_sections": out}
	}))
	s.Handle("users.channelSections.get", w.locked(func(r Request) any {
		i := w.section(r.Form.Get("channel_section_id"))
		if i < 0 {
			return notFound
		}
		return map[string]any{"ok": true, "channel_section": w.sectionObject(i)}
	}))
	s.Handle("users.channelSections.create", w.locked(func(r Request) any {
		if r.Form.Get("name") == "" || !r.Form.Has("emoji") {
			return map[string]any{"ok": false, "error": "invalid_arguments"}
		}
		w.personal.seq++
		sec := &simSection{
			ID: fmt.Sprintf("Ss%04d", w.personal.seq), Name: r.Form.Get("name"), Type: "standard",
			Emoji: r.Form.Get("emoji"), Updated: time.Now().Unix(),
		}
		w.personal.sections = append(w.sidebar(), sec)
		return map[string]any{"ok": true, "channel_section_id": sec.ID}
	}))
	s.Handle("users.channelSections.set", w.locked(func(r Request) any {
		i := w.section(r.Form.Get("channel_section_id"))
		if i < 0 {
			return notFound
		}
		if r.Form.Has("next_channel_section_id") && r.Form.Get("next_channel_section_id") == "" {
			return map[string]any{"ok": false, "error": "invalid_arguments"}
		}
		sec := w.personal.sections[i]
		sec.Name, sec.Emoji, sec.Updated = r.Form.Get("name"), r.Form.Get("emoji"), time.Now().Unix()
		secs := slices.Delete(w.personal.sections, i, i+1)
		at := len(secs)
		if next := r.Form.Get("next_channel_section_id"); next != "" {
			if j := slices.IndexFunc(secs, func(s *simSection) bool { return s.ID == next }); j >= 0 {
				at = j
			}
		}
		w.personal.sections = slices.Insert(secs, at, sec)
		return map[string]any{"ok": true}
	}))
	s.Handle("users.channelSections.delete", w.locked(func(r Request) any {
		i := w.section(r.Form.Get("channel_section_id"))
		if i < 0 {
			return notFound
		}
		w.personal.sections = slices.Delete(w.personal.sections, i, i+1)
		return map[string]any{"ok": true}
	}))
	s.Handle("users.channelSections.channels.bulkUpdate", w.locked(w.bulkUpdate))
}

func (w *Workspace) bulkUpdate(r Request) any {
	type change struct {
		Section  string   `json:"channel_section_id"`
		Channels []string `json:"channel_ids"`
	}
	var insert, remove []change
	for key, out := range map[string]*[]change{"insert": &insert, "remove": &remove} {
		if v := r.Form.Get(key); v != "" {
			if err := json.Unmarshal([]byte(v), out); err != nil {
				return map[string]any{"ok": false, "error": "invalid_arguments"}
			}
		}
	}
	for _, c := range append(slices.Clone(insert), remove...) {
		if w.section(c.Section) < 0 {
			return map[string]any{"ok": false, "error": "section_not_found"}
		}
	}
	now := time.Now().Unix()
	for _, c := range remove {
		sec := w.personal.sections[w.section(c.Section)]
		sec.Channels = slices.DeleteFunc(sec.Channels, func(id string) bool { return slices.Contains(c.Channels, id) })
		sec.Updated = now
	}
	for _, c := range insert {
		for _, other := range w.personal.sections {
			other.Channels = slices.DeleteFunc(other.Channels, func(id string) bool { return slices.Contains(c.Channels, id) })
		}
		sec := w.personal.sections[w.section(c.Section)]
		sec.Channels = append(sec.Channels, c.Channels...)
		sec.Updated = now
	}
	return map[string]any{"ok": true}
}
