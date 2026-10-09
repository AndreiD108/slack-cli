// Package client is the CLI side of the daemon socket. Every transport and
// protocol problem comes back as a failure.Error of class daemon whose next
// step says how to get a working daemon; daemon-reported failures come back
// with the daemon's class unchanged.
package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/AndreiD108/slack-cli/internal/consent"
	"github.com/AndreiD108/slack-cli/internal/ipc"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
)

// DefaultTimeout bounds a finite request. Streams have no timeout.
const DefaultTimeout = 30 * time.Second

var errTimeout = errors.New("daemon request timed out")

// Client talks to the daemon on one socket.
type Client struct {
	socket  string
	http    *http.Client
	timeout time.Duration
}

// New returns a client for the daemon socket at socket. It does not connect.
func New(socket string) *Client {
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return ipc.Dial(ctx, socket)
		},
		DisableCompression: true,
	}
	return &Client{socket: socket, http: &http.Client{Transport: transport}, timeout: DefaultTimeout}
}

// Call is one request to the daemon.
type Call struct {
	Method string
	Path   string
	// Body is sent as JSON when non-nil.
	Body any
	// ConsentCode is sent for routes that change Slack.
	ConsentCode string
	// Login names the login the request acts for; "" is the active login.
	Login string
	// Timeout bounds a finite request; 0 is DefaultTimeout.
	Timeout time.Duration
}

func (c *Client) timeoutOf(call Call) time.Duration {
	if call.Timeout > 0 {
		return call.Timeout
	}
	return c.timeout
}

// Do sends a finite request and decodes the JSON reply into out; a nil out
// discards the body.
func (c *Client) Do(ctx context.Context, call Call, out any) error {
	ctx, cancel := context.WithTimeoutCause(ctx, c.timeoutOf(call), errTimeout)
	defer cancel()
	resp, err := c.send(ctx, call)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := c.check(ctx, call, resp); err != nil {
		return err
	}
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return c.transportErr(ctx, call, err)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return protocolErr(c.socket, fmt.Sprintf("daemon reply to %s %s does not decode: %v", call.Method, call.Path, err))
	}
	return nil
}

// Stream sends a request whose reply is NDJSON and calls each with every
// record line, newline included, until the daemon ends the stream, each
// returns an error, or ctx ends.
func (c *Client) Stream(ctx context.Context, call Call, each func(line []byte) error) error {
	resp, err := c.send(ctx, call)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if err := c.check(ctx, call, resp); err != nil {
		return err
	}
	if ct := resp.Header.Get("Content-Type"); ct != wire.ContentTypeNDJSON {
		return protocolErr(c.socket, fmt.Sprintf("daemon answered %s %s with %q instead of NDJSON", call.Method, call.Path, ct))
	}
	r := bufio.NewReader(resp.Body)
	for {
		line, err := r.ReadBytes('\n')
		if errors.Is(err, io.EOF) {
			if len(bytes.TrimSpace(line)) > 0 {
				return c.transportErr(ctx, call, io.ErrUnexpectedEOF)
			}
			return nil
		}
		if err != nil {
			return c.transportErr(ctx, call, err)
		}
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		if err := each(line); err != nil {
			return err
		}
	}
}

// Health returns the daemon's health reply.
func (c *Client) Health(ctx context.Context) (wire.Health, error) {
	var h wire.Health
	err := c.Do(ctx, Call{Method: http.MethodGet, Path: wire.PathHealth}, &h)
	return h, err
}

// Reload asks the daemon to re-read the login registry.
func (c *Client) Reload(ctx context.Context) (wire.Reload, error) {
	var r wire.Reload
	err := c.Do(ctx, Call{Method: http.MethodPost, Path: wire.PathReload}, &r)
	return r, err
}

func (c *Client) send(ctx context.Context, call Call) (*http.Response, error) {
	var body io.Reader
	if call.Body != nil {
		raw, err := json.Marshal(call.Body)
		if err != nil {
			return nil, fmt.Errorf("encode %s %s request: %w", call.Method, call.Path, err)
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, call.Method, "http://slack-cli"+call.Path, body)
	if err != nil {
		return nil, fmt.Errorf("build %s %s request: %w", call.Method, call.Path, err)
	}
	req.Header.Set(ipc.ProtocolHeader, strconv.Itoa(ipc.Protocol))
	if body != nil {
		req.Header.Set("Content-Type", wire.ContentTypeJSON)
	}
	if call.ConsentCode != "" {
		req.Header.Set(consent.Header, call.ConsentCode)
	}
	if call.Login != "" {
		req.Header.Set(wire.HeaderLogin, call.Login)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, c.transportErr(ctx, call, err)
	}
	return resp, nil
}
