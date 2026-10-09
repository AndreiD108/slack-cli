package fakeslack

import (
	"fmt"
	"net/http"
	"net/url"
	"time"
)

// webPage is the path Slack's desktop app loads to get a workspace token.
const webPage = "ssb/redirect"

// serveWebPage mirrors Slack: a valid d cookie gets 200 with the boot page,
// anything else a 302 to sign-in with an empty body. Requests are recorded
// as method "ssb/redirect"; faults injected for it apply first.
func (s *Server) serveWebPage(w http.ResponseWriter, r *http.Request) {
	req := Request{Method: webPage, Form: url.Values{}, Cookie: r.Header.Get("Cookie"), At: time.Now()}
	s.mu.Lock()
	s.requests = append(s.requests, req)
	var fault *Fault
	if queue := s.faults[webPage]; len(queue) > 0 {
		fault = &queue[0]
		s.faults[webPage] = queue[1:]
	}
	team := s.webTeam
	s.mu.Unlock()

	if fault != nil && fault.apply(w) {
		return
	}
	ck, err := r.Cookie("d")
	if err != nil || ck.Value != url.QueryEscape(s.xoxd) {
		w.Header().Set("Location", "/signin")
		w.WriteHeader(http.StatusFound)
		return
	}
	teamField := ""
	if team != "" {
		teamField = fmt.Sprintf(`,"team_id":%q`, team)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	_, _ = fmt.Fprintf(w, `<html><script>var boot_data = {"version_uid":"fake","api_token":%q%s};</script></html>`, s.xoxc, teamField)
}
