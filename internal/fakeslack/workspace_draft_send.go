package fakeslack

import (
	"encoding/json"
	"slices"
	"strings"
)

func (w *Workspace) publishNativeDraft(r Request) any {
	c, refused := w.writable(r)
	if refused != nil {
		return refused
	}
	d, ok := w.drafts[r.Form.Get("draft_id")]
	if !ok {
		return draftError("draft_not_found")
	}
	if d.Sent {
		return draftError("draft_already_sent")
	}
	if d.Deleted {
		return draftError("draft_already_deleted")
	}
	m := SimMessage{TS: w.now(), User: w.UserID, Text: escapes.Replace(r.Form.Get("text")), Blocks: json.RawMessage(r.Form.Get("blocks")), ClientMsgID: r.Form.Get("client_msg_id")}
	parent := r.Form.Get("thread_ts")
	sharing := r.Form.Has("files")
	if sharing {
		m.Text = escapes.Replace(r.Form.Get("comment"))
		for _, id := range strings.Split(r.Form.Get("files"), ",") {
			f, ok := w.files.shared[id]
			if !ok {
				return draftError("file_not_found")
			}
			m.Files = append(m.Files, f.SimFile)
		}
	}

	if parent == "" {
		c.messages = append(c.messages, &simMsg{SimMessage: m})
	} else {
		i := slices.IndexFunc(c.messages, func(p *simMsg) bool { return p.TS == parent })
		if i < 0 {
			return draftError("thread_not_found")
		}
		if r.Form.Get("reply_broadcast") == "true" || r.Form.Get("broadcast") == "true" {
			m.Subtype = "thread_broadcast"
		}
		c.messages[i].replies = append(c.messages[i].replies, m)
	}
	for _, f := range m.Files {
		stored := w.files.shared[f.ID]
		stored.channel, stored.ts, stored.threadTS, stored.public = c.ID, m.TS, parent, c.Kind == "channel"
	}
	d.Sent, d.Version = true, w.now()
	w.drafts[d.ID] = d
	if sharing {
		return map[string]any{"ok": true, "file_msg_ts": m.TS}
	}
	return map[string]any{"ok": true, "channel": c.ID, "ts": m.TS, "message": m.object()}
}
