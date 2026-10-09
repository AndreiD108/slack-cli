// Package fakeslack is a local Slack API server for integration tests. It
// checks the session request shape, serves fixtures or scripted replies, and
// injects faults: 429 with Retry-After, connection resets, server errors, and
// Slack error codes.
package fakeslack

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"time"
)

// Request is one call the server received.
type Request struct {
	Method string // Slack method, e.g. conversations.history
	Form   url.Values
	Cookie string // raw Cookie header
	Auth   string // raw Authorization header; file transfers only
	At     time.Time
}

// Handler computes a reply for one request: HTTP status and body.
type Handler func(Request) (int, []byte)

// Server is a running fake. Close it when the test ends.
type Server struct {
	URL string // base for slackapi.Options.BaseURL

	srv  *httptest.Server
	xoxc string
	xoxd string

	mu       sync.Mutex
	webTeam  string
	socket   *Socket
	handlers map[string]Handler
	raw      map[string]http.HandlerFunc // by path prefix; file transfers
	faults   map[string][]Fault
	requests []Request
}

// New starts a server that accepts only the given session: form token xoxc
// and a URL-encoded d cookie whose decoded value is xoxd.
func New(xoxc, xoxd string) *Server {
	s := &Server{xoxc: xoxc, xoxd: xoxd, webTeam: "T0000000001", handlers: map[string]Handler{}, raw: map[string]http.HandlerFunc{}, faults: map[string][]Fault{}}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.srv.URL
	return s
}

// Close stops the server.
func (s *Server) Close() { s.srv.Close() }

// Handle sets the handler for a Slack method.
func (s *Server) Handle(method string, h Handler) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.handlers[method] = h
}

// Reply serves body for every call to method.
func (s *Server) Reply(method string, body []byte) {
	s.Handle(method, func(Request) (int, []byte) { return http.StatusOK, body })
}

// ReplyPages serves cursor-paged replies: pages maps the request's cursor
// ("" for the first page) to the body. An unknown cursor gets invalid_cursor.
func (s *Server) ReplyPages(method string, pages map[string][]byte) {
	s.Handle(method, func(r Request) (int, []byte) {
		body, ok := pages[r.Form.Get("cursor")]
		if !ok {
			return http.StatusOK, slackError("invalid_cursor")
		}
		return http.StatusOK, body
	})
}

// Inject queues faults for method; each call consumes one, in order, before
// the handler runs.
func (s *Server) Inject(method string, faults ...Fault) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.faults[method] = append(s.faults[method], faults...)
}

// Requests returns every request received, in arrival order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// RequestsFor returns the requests for one method.
func (s *Server) RequestsFor(method string) []Request {
	var out []Request
	for _, r := range s.Requests() {
		if r.Method == method {
			out = append(out, r)
		}
	}
	return out
}

// SetWebPage sets what /ssb/redirect serves a valid d cookie: a page holding
// the server's xoxc as api_token and teamID ("" omits the team).
func (s *Server) SetWebPage(teamID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.webTeam = teamID
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/"+webPage && r.Method == http.MethodGet {
		s.serveWebPage(w, r)
		return
	}
	if r.URL.Path == socketPath {
		s.mu.Lock()
		k := s.socket
		s.mu.Unlock()
		if k != nil {
			k.serve(w, r)
			return
		}
	}
	if h := s.rawRoute(r.URL.Path); h != nil {
		h(w, r)
		return
	}
	method, ok := strings.CutPrefix(r.URL.Path, "/api/")
	if !ok || r.Method != http.MethodPost {
		http.NotFound(w, r)
		return
	}
	_ = r.ParseForm()
	req := Request{Method: method, Form: r.PostForm, Cookie: r.Header.Get("Cookie"), At: time.Now()}

	s.mu.Lock()
	s.requests = append(s.requests, req)
	var fault *Fault
	if queue := s.faults[method]; len(queue) > 0 {
		fault = &queue[0]
		s.faults[method] = queue[1:]
	}
	handler := s.handlers[method]
	s.mu.Unlock()

	if fault != nil && fault.apply(w) {
		return
	}
	status, body := http.StatusOK, slackError("unknown_method")
	if code := s.authError(r, req); code != "" {
		body = slackError(code)
	} else if handler != nil {
		status, body = handler(req)
	}
	if fault != nil {
		for _, c := range fault.cookies {
			w.Header().Add("Set-Cookie", c)
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}

// authError mirrors Slack: a missing token is not_authed, a wrong token or a
// d cookie that is absent, wrong, or not URL-encoded is invalid_auth.
func (s *Server) authError(r *http.Request, req Request) string {
	if req.Form.Get("token") == "" {
		return "not_authed"
	}
	ck, err := r.Cookie("d")
	if err != nil || req.Form.Get("token") != s.xoxc || ck.Value != url.QueryEscape(s.xoxd) {
		return "invalid_auth"
	}
	return ""
}

func slackError(code string) []byte {
	b, _ := json.Marshal(map[string]any{"ok": false, "error": code})
	return b
}

// Fault is one injected misbehavior.
type Fault struct {
	status     int
	retryAfter string
	code       string
	reset      bool
	cookies    []string
	before     func()
}

// RateLimit replies 429 with the given Retry-After header ("" omits it).
func RateLimit(retryAfter string) Fault {
	return Fault{status: http.StatusTooManyRequests, retryAfter: retryAfter}
}

// Status replies with an HTTP status and an empty body.
func Status(code int) Fault { return Fault{status: code} }

// SlackError replies 200 with {"ok":false,"error":code}.
func SlackError(code string) Fault { return Fault{code: code} }

// Reset reads the request, then drops the connection without a reply.
func Reset() Fault { return Fault{reset: true} }

// SetCookie serves the normal reply with these Set-Cookie header values.
func SetCookie(values ...string) Fault { return Fault{cookies: values} }

// Before calls fn, then serves the normal reply.
func Before(fn func()) Fault { return Fault{before: fn} }

// apply writes the fault; false means the normal reply should follow.
func (f *Fault) apply(w http.ResponseWriter) bool {
	if f.before != nil {
		f.before()
	}
	switch {
	case f.reset:
		conn, _, err := http.NewResponseController(w).Hijack()
		if err != nil {
			panic("fakeslack: cannot hijack connection: " + err.Error())
		}
		if tcp, ok := conn.(*net.TCPConn); ok {
			_ = tcp.SetLinger(0) // RST rather than FIN
		}
		_ = conn.Close()
	case f.code != "":
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write(slackError(f.code))
	case f.status != 0:
		if f.retryAfter != "" {
			w.Header().Set("Retry-After", f.retryAfter)
		}
		w.WriteHeader(f.status)
	default:
		return false
	}
	return true
}

// HandleRaw serves non-API paths under prefix, recording each request as
// method: the file transfer endpoints Slack hosts outside /api/.
func (s *Server) HandleRaw(prefix, method string, h http.HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.raw[prefix] = func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, Request{Method: method, Cookie: r.Header.Get("Cookie"), Auth: r.Header.Get("Authorization"), At: time.Now()})
		s.mu.Unlock()
		h(w, r)
	}
}

func (s *Server) rawRoute(path string) http.HandlerFunc {
	s.mu.Lock()
	defer s.mu.Unlock()
	for prefix, h := range s.raw {
		if strings.HasPrefix(path, prefix) {
			return h
		}
	}
	return nil
}

// bearerOK reports a request carrying the session token as a bearer.
func (s *Server) bearerOK(r *http.Request) bool {
	return r.Header.Get("Authorization") == "Bearer "+s.xoxc
}

// cookieOK reports a request carrying the session's URL-encoded d cookie.
func (s *Server) cookieOK(r *http.Request) bool {
	ck, err := r.Cookie("d")
	return err == nil && ck.Value == url.QueryEscape(s.xoxd)
}
