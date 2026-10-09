// Package slackws keeps one login's Slack websocket open: the handshake,
// hello, client pings, reconnect_url, and reconnects with backoff. It hands
// every other frame to the caller and knows nothing about what they mean.
package slackws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"time"

	"github.com/coder/websocket"
)

// Endpoint says where and how to connect. Both URLs and headers carry
// credentials: the package never logs them.
type Endpoint interface {
	// Fresh asks Slack for a new websocket URL.
	Fresh(ctx context.Context) (string, http.Header, error)
	// Reconnect builds the handshake for a reconnect_url Slack sent.
	Reconnect(ctx context.Context, raw string) (string, http.Header, error)
}

// Frame is one event frame: its type and subtype and the whole JSON object.
type Frame struct {
	Type    string
	Subtype string
	Raw     json.RawMessage
}

// Options configure Run. Zero values take the defaults.
type Options struct {
	Endpoint   Endpoint
	HTTPClient *http.Client
	Log        *slog.Logger
	// OnDown runs before the first connect and after every connection that
	// reached hello, before reconnecting; an error ends Run.
	OnDown func(ctx context.Context, cause error) error
	// OnLive runs when a connection receives hello.
	OnLive func(ctx context.Context)
	// OnFrame receives every frame that is not a control frame; an error
	// ends Run.
	OnFrame func(ctx context.Context, f Frame) error
	// Fatal reports errors that end Run instead of a reconnect, such as a
	// rejected session.
	Fatal func(error) bool
	// PingInterval spaces client pings; a ping still unanswered when the
	// next is due drops the connection. Default 20 s.
	PingInterval time.Duration
	// HelloTimeout bounds the wait for hello after the handshake. Default 30 s.
	HelloTimeout time.Duration
	// Backoff is the wait before reconnect attempt n (1-based). Default
	// DefaultBackoff.
	Backoff func(n int) time.Duration
	// StableAfter is how long a connection stays live before the backoff
	// resets. Default 1 minute.
	StableAfter time.Duration
	// Drop ends the current connection on receive, as a network failure
	// would; nil never drops.
	Drop <-chan struct{}
}

// Errors that end one connection.
var (
	ErrMissedPong = errors.New("slack did not answer a ping")
	ErrGoodbye    = errors.New("slack said goodbye")
	ErrNoHello    = errors.New("slack sent no hello")
	ErrDropped    = errors.New("connection dropped on request")
)

// readLimit bounds one frame; Slack's are far smaller.
const readLimit = 16 << 20

// DefaultBackoff doubles from 1 s to a 60 s cap and picks uniformly in the
// upper half.
func DefaultBackoff(n int) time.Duration {
	d := min(time.Second<<min(max(n-1, 0), 6), time.Minute)
	return d/2 + rand.N(d/2+1)
}

// Run keeps a connection open until ctx ends or an error is fatal. It
// returns nil when ctx ends.
func Run(ctx context.Context, opts Options) error {
	opts.defaults()
	r := &runner{opts: opts}
	if err := opts.OnDown(ctx, nil); err != nil {
		return err
	}
	attempt := 0
	for {
		liveFor, err := r.connect(ctx)
		if ctx.Err() != nil {
			return nil //nolint:nilerr // shutdown, not a failure
		}
		if opts.Fatal(err) {
			return err
		}
		if stop, ok := errors.AsType[*stopError](err); ok {
			return stop.err
		}
		if liveFor > 0 {
			if derr := opts.OnDown(ctx, err); derr != nil {
				return derr
			}
		}
		if liveFor >= opts.StableAfter {
			attempt = 0
		}
		attempt++
		wait := opts.Backoff(attempt)
		opts.Log.Info("websocket down; reconnecting", "after", wait, "cause", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(wait):
		}
	}
}

// stopError carries a callback's error out of a connection to end Run.
type stopError struct{ err error }

func (e *stopError) Error() string { return e.err.Error() }

func (o *Options) defaults() {
	if o.Log == nil {
		o.Log = slog.New(slog.DiscardHandler)
	}
	if o.OnDown == nil {
		o.OnDown = func(context.Context, error) error { return nil }
	}
	if o.OnLive == nil {
		o.OnLive = func(context.Context) {}
	}
	if o.OnFrame == nil {
		o.OnFrame = func(context.Context, Frame) error { return nil }
	}
	if o.Fatal == nil {
		o.Fatal = func(error) bool { return false }
	}
	if o.PingInterval <= 0 {
		o.PingInterval = 20 * time.Second
	}
	if o.HelloTimeout <= 0 {
		o.HelloTimeout = 30 * time.Second
	}
	if o.Backoff == nil {
		o.Backoff = DefaultBackoff
	}
	if o.StableAfter <= 0 {
		o.StableAfter = time.Minute
	}
}

type runner struct {
	opts      Options
	reconnect string // reconnect_url Slack last sent; tried first, once
}

// dial connects through a stored reconnect_url first and falls back to a
// fresh URL.
func (r *runner) dial(ctx context.Context) (*websocket.Conn, error) {
	if raw := r.reconnect; raw != "" {
		r.reconnect = ""
		u, h, err := r.opts.Endpoint.Reconnect(ctx, raw)
		if err == nil {
			conn, err := r.handshake(ctx, u, h)
			if err == nil {
				return conn, nil
			}
			r.opts.Log.Info("reconnect_url refused; asking for a new URL", "cause", err)
		}
	}
	u, h, err := r.opts.Endpoint.Fresh(ctx)
	if err != nil {
		return nil, err
	}
	return r.handshake(ctx, u, h)
}

func (r *runner) handshake(ctx context.Context, u string, h http.Header) (*websocket.Conn, error) {
	conn, resp, err := websocket.Dial(ctx, u, &websocket.DialOptions{HTTPHeader: h, HTTPClient: r.opts.HTTPClient})
	if resp != nil && resp.Body != nil {
		_ = resp.Body.Close()
	}
	if err != nil {
		return nil, scrub(err, resp)
	}
	conn.SetReadLimit(readLimit)
	return conn, nil
}

// scrub drops the URL, and the token in it, from a dial error.
func scrub(err error, resp *http.Response) error {
	if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("websocket handshake: HTTP %d", resp.StatusCode)
	}
	if ue, ok := errors.AsType[*url.Error](err); ok {
		return fmt.Errorf("websocket handshake: %w", ue.Err)
	}
	return errors.New("websocket handshake failed")
}

// connect runs one connection and reports how long it was live (0 when it
// never received hello) and why it ended.
func (r *runner) connect(ctx context.Context) (time.Duration, error) {
	conn, err := r.dial(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = conn.CloseNow() }()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	frames := make(chan []byte)
	readErr := make(chan error, 1)
	go func() {
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				readErr <- err
				return
			}
			select {
			case frames <- b:
			case <-ctx.Done():
				return
			}
		}
	}()
	s := &session{runner: r, conn: conn}
	hello := time.NewTimer(r.opts.HelloTimeout)
	defer hello.Stop()
	ping := time.NewTicker(r.opts.PingInterval)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return s.liveFor(), ctx.Err()
		case <-r.opts.Drop:
			return s.liveFor(), ErrDropped
		case err := <-readErr:
			return s.liveFor(), fmt.Errorf("websocket read: %w", err)
		case <-hello.C:
			if s.since.IsZero() {
				return 0, ErrNoHello
			}
		case <-ping.C:
			if err := s.ping(ctx); err != nil {
				return s.liveFor(), err
			}
		case b := <-frames:
			if err := s.frames(ctx, b); err != nil {
				return s.liveFor(), err
			}
		}
	}
}

// session is one connection's state.
type session struct {
	*runner
	conn    *websocket.Conn
	since   time.Time // hello time; zero before it
	nextID  int
	waiting int // id of the unanswered ping; 0 when none
}

func (s *session) liveFor() time.Duration {
	if s.since.IsZero() {
		return 0
	}
	return max(time.Since(s.since), time.Nanosecond)
}

func (s *session) ping(ctx context.Context) error {
	if s.waiting != 0 {
		return ErrMissedPong
	}
	s.nextID++
	s.waiting = s.nextID
	b, _ := json.Marshal(map[string]any{"id": s.nextID, "type": "ping"})
	if err := s.conn.Write(ctx, websocket.MessageText, b); err != nil {
		return fmt.Errorf("websocket ping: %w", err)
	}
	return nil
}

// frames handles one websocket message: an object, or an array of them.
func (s *session) frames(ctx context.Context, b []byte) error {
	b = bytes.TrimSpace(b)
	if len(b) > 0 && b[0] == '[' {
		var batch []json.RawMessage
		if err := json.Unmarshal(b, &batch); err != nil {
			s.opts.Log.Warn("undecodable websocket frame dropped", "bytes", len(b))
			return nil
		}
		for _, one := range batch {
			if err := s.frame(ctx, one); err != nil {
				return err
			}
		}
		return nil
	}
	return s.frame(ctx, b)
}

func (s *session) frame(ctx context.Context, b []byte) error {
	var head struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		ReplyTo int    `json:"reply_to"`
		URL     string `json:"url"`
		Error   struct {
			Code int    `json:"code"`
			Msg  string `json:"msg"`
		} `json:"error"`
	}
	if err := json.Unmarshal(b, &head); err != nil {
		s.opts.Log.Warn("undecodable websocket frame dropped", "bytes", len(b))
		return nil
	}
	switch head.Type {
	case "hello":
		if s.since.IsZero() {
			s.since = time.Now()
			s.opts.OnLive(ctx)
		}
	case "pong":
		if head.ReplyTo == s.waiting {
			s.waiting = 0
		}
	case "reconnect_url":
		s.reconnect = head.URL
	case "goodbye":
		return ErrGoodbye
	case "error":
		if head.Error.Code == 1 {
			s.reconnect = ""
		}
		return fmt.Errorf("slack websocket error %d: %s", head.Error.Code, head.Error.Msg)
	case "":
	default:
		if err := s.opts.OnFrame(ctx, Frame{Type: head.Type, Subtype: head.Subtype, Raw: b}); err != nil {
			return &stopError{err: err}
		}
	}
	return nil
}
