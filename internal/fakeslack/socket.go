package fakeslack

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/coder/websocket"
)

const socketPath = "/websocket/"

// Socket is the fake's websocket side. client.getWebSocketURL points at it;
// a handshake with the server's session gets hello, and client pings get a
// pong. Tests push events and drop connections through it.
type Socket struct {
	srv *Server

	mu       sync.Mutex
	conn     *websocket.Conn // the live connection; nil when none
	dials    []url.Values
	connects int
	silent   bool // pings go unanswered
	changed  chan struct{}
}

// ServeSocket answers client.getWebSocketURL with the fake's socket URL and
// returns its controller.
func (s *Server) ServeSocket() *Socket {
	s.mu.Lock()
	if s.socket == nil {
		s.socket = &Socket{srv: s, changed: make(chan struct{})}
	}
	k := s.socket
	s.mu.Unlock()
	primary := "ws" + strings.TrimPrefix(s.URL, "http") + socketPath
	s.Handle("client.getWebSocketURL", func(Request) (int, []byte) {
		body, _ := json.Marshal(map[string]any{
			"ok": true, "primary_websocket_url": primary, "fallback_websocket_url": primary,
			"ttl_seconds": 604800, "routing_context": "T0FAKE-1",
		})
		return http.StatusOK, body
	})
	return k
}

func (k *Socket) serve(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ck, err := r.Cookie("d")
	if q.Get("token") != k.srv.xoxc || err != nil || ck.Value != url.QueryEscape(k.srv.xoxd) {
		http.Error(w, "invalid_auth", http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: []string{"app.slack.com"}})
	if err != nil {
		return
	}
	k.mu.Lock()
	if k.conn != nil {
		_ = k.conn.CloseNow()
	}
	k.conn = conn
	k.dials = append(k.dials, q)
	k.connects++
	k.mu.Unlock()
	ctx := r.Context()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"type":"hello"}`)); err == nil {
		k.notify()
		k.answer(ctx, conn)
	}
	k.mu.Lock()
	if k.conn == conn {
		k.conn = nil
	}
	k.mu.Unlock()
	_ = conn.CloseNow()
	k.notify()
}

// answer replies to pings until the connection ends.
func (k *Socket) answer(ctx context.Context, conn *websocket.Conn) {
	for {
		_, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		var m struct {
			ID   int    `json:"id"`
			Type string `json:"type"`
		}
		if json.Unmarshal(b, &m) != nil || m.Type != "ping" {
			continue
		}
		k.mu.Lock()
		silent := k.silent
		k.mu.Unlock()
		if silent {
			continue
		}
		pong, _ := json.Marshal(map[string]any{"type": "pong", "reply_to": m.ID})
		if conn.Write(ctx, websocket.MessageText, pong) != nil {
			return
		}
	}
}

func (k *Socket) notify() {
	k.mu.Lock()
	defer k.mu.Unlock()
	close(k.changed)
	k.changed = make(chan struct{})
}

// ErrNoConnection means no client is connected.
var ErrNoConnection = errors.New("fakeslack: no websocket connection")

// Push sends one event to the connected client.
func (k *Socket) Push(ctx context.Context, event any) error {
	b, err := json.Marshal(event)
	if err != nil {
		return err
	}
	k.mu.Lock()
	conn := k.conn
	k.mu.Unlock()
	if conn == nil {
		return ErrNoConnection
	}
	return conn.Write(ctx, websocket.MessageText, b)
}

// Drop ends the connection abruptly, as a network failure would.
func (k *Socket) Drop() {
	k.mu.Lock()
	conn := k.conn
	k.mu.Unlock()
	if conn != nil {
		_ = conn.CloseNow()
	}
}

// Silence stops or resumes answering pings.
func (k *Socket) Silence(on bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.silent = on
}

// Dials returns the query of every accepted handshake.
func (k *Socket) Dials() []url.Values {
	k.mu.Lock()
	defer k.mu.Unlock()
	return append([]url.Values(nil), k.dials...)
}

// WaitConnected waits until n handshakes have been accepted and one is open.
func (k *Socket) WaitConnected(ctx context.Context, n int) error {
	for {
		k.mu.Lock()
		ok, changed := k.connects >= n && k.conn != nil, k.changed
		k.mu.Unlock()
		if ok {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}
