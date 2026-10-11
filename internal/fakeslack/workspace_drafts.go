package fakeslack

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// SimDraft is a native unpublished draft, including terminal state for info.
type SimDraft struct {
	ID              string          `json:"id"`
	TeamID          string          `json:"team_id"`
	UserID          string          `json:"user_id"`
	ClientMsgID     string          `json:"client_msg_id"`
	Version         string          `json:"last_updated_ts"`
	Created         int64           `json:"date_created"`
	Scheduled       int64           `json:"date_scheduled"`
	Stashed         int64           `json:"date_stashed"`
	FromComposer    bool            `json:"is_from_composer"`
	Deleted         bool            `json:"is_deleted"`
	Sent            bool            `json:"is_sent"`
	Blocks          json.RawMessage `json:"blocks"`
	Destinations    json.RawMessage `json:"destinations"`
	FileIDs         []string        `json:"file_ids"`
	Attachments     json.RawMessage `json:"attachments,omitempty"`
	Unfurl          json.RawMessage `json:"unfurl,omitempty"`
	FilePermissions json.RawMessage `json:"file_permissions,omitempty"`
}

// PutDraft seeds or changes a human draft; an empty version gets a new revision.
func (w *Workspace) PutDraft(d SimDraft) SimDraft {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.drafts == nil {
		w.drafts = map[string]SimDraft{}
	}
	if d.ID == "" {
		d.ID = fmt.Sprintf("Df%08d", len(w.drafts)+1)
	}
	if d.TeamID == "" {
		d.TeamID = w.TeamID
	}
	if d.UserID == "" {
		d.UserID = w.UserID
	}
	if d.Version == "" {
		d.Version = w.now()
	}
	w.drafts[d.ID] = d
	return d
}

// ServeDrafts serves native draft lists and version-fenced writes.
func (s *Server) ServeDrafts(w *Workspace) {
	w.mu.Lock()
	if w.drafts == nil {
		w.drafts = map[string]SimDraft{}
	}
	w.mu.Unlock()
	s.Handle("drafts.list", w.locked(w.listDrafts))
	s.Handle("drafts.info", w.locked(func(r Request) any {
		d, ok := w.drafts[r.Form.Get("draft_id")]
		if !ok {
			return draftError("draft_not_found")
		}
		return w.draftReply(d)
	}))
	s.Handle("drafts.create", w.locked(w.createDraft))
	s.Handle("drafts.update", w.locked(w.updateDraft))
	s.Handle("drafts.delete", w.locked(func(r Request) any {
		d, refused := w.draftWritable(r)
		if refused != nil {
			return refused
		}
		d.Deleted, d.Version = true, w.now()
		w.drafts[d.ID] = d
		return map[string]any{"ok": true}
	}))
}

func draftError(code string) any { return map[string]any{"ok": false, "error": code} }

func (w *Workspace) draftFiles(ds []SimDraft) []any {
	out := []any{}
	seen := map[string]bool{}
	for _, d := range ds {
		for _, id := range d.FileIDs {
			if f := w.files.shared[id]; f != nil && !seen[id] {
				out = append(out, f.object())
				seen[id] = true
			}
		}
	}
	return out
}

func (w *Workspace) draftReply(d SimDraft) any {
	return map[string]any{"ok": true, "draft": d, "files": w.draftFiles([]SimDraft{d})}
}

func (w *Workspace) listDrafts(r Request) any {
	ds := []SimDraft{}
	for _, d := range w.drafts {
		if d.Deleted || d.Sent || (r.Form.Get("next_ts") != "" && d.Version >= r.Form.Get("next_ts")) {
			continue
		}
		ds = append(ds, d)
	}
	slices.SortFunc(ds, func(a, b SimDraft) int { return strings.Compare(b.Version, a.Version) })
	limit, err := strconv.Atoi(r.Form.Get("limit"))
	if err != nil || limit <= 0 {
		limit = 100
	}
	more := len(ds) > limit
	ds = ds[:min(limit, len(ds))]
	return map[string]any{"ok": true, "drafts": ds, "files": w.draftFiles(ds), "has_more": more}
}

func draftInput(r Request) (SimDraft, error) {
	var d SimDraft
	obj := map[string]any{}
	for _, key := range []string{"blocks", "destinations", "file_ids", "attachments", "unfurl", "file_permissions"} {
		if r.Form.Has(key) {
			obj[key] = json.RawMessage(r.Form.Get(key))
		}
	}
	obj["client_msg_id"] = r.Form.Get("client_msg_id")
	obj["is_from_composer"] = r.Form.Get("is_from_composer") == "true"
	for _, key := range []string{"date_scheduled", "date_stashed"} {
		obj[key], _ = strconv.ParseInt(r.Form.Get(key), 10, 64)
	}
	raw, err := json.Marshal(obj)
	if err == nil {
		err = json.Unmarshal(raw, &d)
	}
	if err == nil && (len(d.Blocks) == 0 || len(d.Destinations) == 0 || d.FileIDs == nil) {
		err = fmt.Errorf("missing draft fields")
	}
	return d, err
}

func draftComposer(d SimDraft) string {
	var dest []struct {
		Channel string `json:"channel_id"`
		Thread  string `json:"thread_ts"`
	}
	if json.Unmarshal(d.Destinations, &dest) != nil || len(dest) != 1 {
		return ""
	}
	return dest[0].Channel + ":" + dest[0].Thread
}

func (w *Workspace) occupiedDraft(d SimDraft) bool {
	if d.FromComposer {
		return false
	}
	for _, other := range w.drafts {
		if other.ID != d.ID && !other.Deleted && !other.Sent && !other.FromComposer && draftComposer(other) == draftComposer(d) {
			return true
		}
	}
	return false
}

func (w *Workspace) createDraft(r Request) any {
	d, err := draftInput(r)
	if err != nil {
		return draftError("invalid_arguments")
	}
	if w.occupiedDraft(d) {
		return draftError("attached_draft_exists")
	}
	d.ID, d.TeamID, d.UserID = fmt.Sprintf("Df%08d", len(w.drafts)+1), w.TeamID, w.UserID
	d.Version = w.now()
	w.drafts[d.ID] = d
	return w.draftReply(d)
}

func (w *Workspace) draftWritable(r Request) (SimDraft, any) {
	d, ok := w.drafts[r.Form.Get("draft_id")]
	if !ok || d.Deleted || d.Sent {
		return d, draftError("draft_not_found")
	}
	// Only six-digit native tokens are modeled; comparisons never use floats.
	micros := func(v string) (int64, error) {
		sec, frac, ok := strings.Cut(v, ".")
		if !ok || len(frac) != 6 {
			return 0, fmt.Errorf("invalid precision")
		}
		return strconv.ParseInt(sec+frac, 10, 64)
	}
	sent, err := micros(r.Form.Get("client_last_updated_ts"))
	if err != nil {
		return d, draftError("invalid_arguments")
	}
	current, err := micros(d.Version)
	if err != nil || sent <= current {
		return d, draftError("draft_has_conflict")
	}
	return d, nil
}

func (w *Workspace) updateDraft(r Request) any {
	old, refused := w.draftWritable(r)
	if refused != nil {
		return refused
	}
	d, err := draftInput(r)
	if err != nil {
		return draftError("invalid_arguments")
	}
	d.ID, d.TeamID, d.UserID, d.Created = old.ID, old.TeamID, old.UserID, old.Created
	if w.occupiedDraft(d) {
		return draftError("attached_draft_exists")
	}
	d.Version = w.now()
	w.drafts[d.ID] = d
	return w.draftReply(d)
}
