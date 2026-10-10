package fakeslack

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
)

// serveSearch answers search.messages from the workspace: every message and
// reply of a public channel or a member conversation, newest first, pages
// numbered from 1. The query is words that must all appear in the text and
// an optional after:YYYY-MM-DD, which keeps messages posted after that UTC
// day. Replies carry thread_ts only in the permalink, as Slack's do.
func (w *Workspace) serveSearch(s *Server) {
	s.Handle("search.messages", w.locked(w.search))
}

type searchHit struct {
	conv   *simConv
	msg    SimMessage
	thread string // parent ts for a reply or a thread parent; "" otherwise
}

func (w *Workspace) search(r Request) any {
	words, after, threads, err := parseQuery(r.Form.Get("query"))
	if err != nil {
		return map[string]any{"ok": false, "error": "invalid_query"}
	}
	var hits []searchHit
	for _, c := range w.convs {
		public := c.Kind == "channel" && !c.MembersOnly
		if !c.member() && !public {
			continue
		}
		for _, p := range c.messages {
			thread := ""
			if len(p.replies) > 0 {
				thread = p.TS
			}
			hits = append(hits, searchHit{conv: c, msg: p.SimMessage, thread: thread})
			for _, rep := range p.replies {
				hits = append(hits, searchHit{conv: c, msg: rep, thread: p.TS})
			}
		}
	}
	hits = slices.DeleteFunc(hits, func(h searchHit) bool {
		if after != "" && compareTS(h.msg.TS, after) <= 0 {
			return true
		}
		if threads && h.thread == "" {
			return true
		}
		for _, word := range words {
			if !strings.Contains(h.msg.Text, word) {
				return true
			}
		}
		return false
	})
	slices.SortFunc(hits, func(a, b searchHit) int { return cmp.Compare(b.msg.TS, a.msg.TS) })
	count, _ := strconv.Atoi(r.Form.Get("count"))
	if count <= 0 || count > 100 {
		count = 20
	}
	page, _ := strconv.Atoi(r.Form.Get("page"))
	page = max(page, 1)
	pages := max((len(hits)+count-1)/count, 1)
	start := min((page-1)*count, len(hits))
	end := min(start+count, len(hits))
	matches := make([]any, 0, end-start)
	for _, h := range hits[start:end] {
		link := fmt.Sprintf("https://sim.slack.com/archives/%s/p%s", h.conv.ID, strings.ReplaceAll(h.msg.TS, ".", ""))
		if h.thread != "" {
			link += "?thread_ts=" + h.thread
		}
		matches = append(matches, map[string]any{
			"type": "message", "ts": h.msg.TS, "text": h.msg.Text, "user": h.msg.User, "permalink": link,
			"channel": map[string]any{"id": h.conv.ID, "name": h.conv.Name},
		})
	}
	return map[string]any{"ok": true, "messages": map[string]any{
		"total": len(hits), "matches": matches,
		"paging": map[string]any{"count": count, "total": len(hits), "page": page, "pages": pages},
	}}
}

// parseQuery splits a query into words and the modifiers Slack search
// accepts here: after:YYYY-MM-DD (matches after the end of that UTC day, as
// a Slack timestamp) and is:thread (parents with replies and the replies).
func parseQuery(q string) (words []string, after string, threads bool, err error) {
	for _, tok := range strings.Fields(q) {
		if date, ok := strings.CutPrefix(tok, "after:"); ok {
			day, err := time.Parse(time.DateOnly, date)
			if err != nil {
				return nil, "", false, err
			}
			after = fmt.Sprintf("%d.000000", day.Add(24*time.Hour).Unix()-1)
			continue
		}
		if tok == "is:thread" {
			threads = true
			continue
		}
		words = append(words, tok)
	}
	return words, after, threads, nil
}
