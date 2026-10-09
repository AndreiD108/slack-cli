// Package slackapi is the daemon's Slack HTTP client for browser sessions:
// form-encoded xoxc token, d cookie, one pace clock per login.
package slackapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync/atomic"
	"time"
)

// Session is one login's credentials as the registry holds them.
type Session struct {
	Workspace  string // host, e.g. acme.slack.com
	XOXC       string
	XOXD       string // URL-decoded; the client encodes it for the Cookie header
	Generation uint64
}

// Credentials yields the current session for every request, so a re-login
// takes effect without rebuilding the client.
type Credentials interface {
	Session(ctx context.Context) (Session, error)
}

// Rotation is a d cookie Slack offered in a response. XOXD is URL-decoded.
type Rotation struct {
	Method     string
	Generation uint64
	XOXD       string
	Expires    time.Time
}

// Options configure a Client. Zero values take the defaults.
type Options struct {
	Credentials Credentials
	HTTPClient  *http.Client
	Logger      *slog.Logger
	Clock       Clock
	Interval    time.Duration // minimum spacing of request starts; default DefaultInterval
	MaxAttempts int           // total attempts for a read; default 4
	// MaxRetryWait bounds one backoff or Retry-After wait inside a read;
	// a longer Retry-After returns RateLimitedError. Default 60s.
	MaxRetryWait   time.Duration
	RequestTimeout time.Duration // per attempt; default 60s
	// Jitter maps a backoff delay to the delay actually slept; default
	// picks uniformly in [d/2, d].
	Jitter func(d time.Duration) time.Duration
	// OnRotation receives d cookies Slack sets; whether to persist them is
	// the caller's decision. Rotations are always logged and counted.
	OnRotation func(Rotation)
	// OnSessionInvalid receives every SessionInvalidError before the caller
	// does, so expiry handling cannot depend on each caller reporting it.
	OnSessionInvalid func(*SessionInvalidError)
	// BaseURL replaces https://<workspace> for fake servers in tests.
	BaseURL string
}

// Client issues Slack API calls for one login. Safe for concurrent use.
type Client struct {
	creds        Credentials
	http         *http.Client
	log          *slog.Logger
	clock        Clock
	pace         *pacer
	maxAttempts  int
	maxRetryWait time.Duration
	timeout      time.Duration
	jitter       func(time.Duration) time.Duration
	onRotation   func(Rotation)
	onInvalid    func(*SessionInvalidError)
	baseURL      string
	rotations    atomic.Int64
}

// New builds a Client; Credentials is required.
func New(opts Options) *Client {
	if opts.Credentials == nil {
		panic("slackapi: Options.Credentials is required")
	}
	c := &Client{
		creds:        opts.Credentials,
		log:          newRedactingLogger(opts.Logger),
		clock:        opts.Clock,
		maxAttempts:  opts.MaxAttempts,
		maxRetryWait: opts.MaxRetryWait,
		timeout:      opts.RequestTimeout,
		jitter:       opts.Jitter,
		onRotation:   opts.OnRotation,
		onInvalid:    opts.OnSessionInvalid,
		baseURL:      strings.TrimSuffix(opts.BaseURL, "/"),
	}
	hc := http.Client{}
	if opts.HTTPClient != nil {
		hc = *opts.HTTPClient
	}
	// A redirect would resend the form, token included, outside pacing and
	// possibly to another host; the 3xx is returned as the reply instead.
	hc.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	c.http = &hc
	if c.clock == nil {
		c.clock = realClock{}
	}
	if c.maxAttempts <= 0 {
		c.maxAttempts = 4
	}
	if c.maxRetryWait <= 0 {
		c.maxRetryWait = time.Minute
	}
	if c.timeout <= 0 {
		c.timeout = time.Minute
	}
	if c.jitter == nil {
		c.jitter = halfJitter
	}
	interval := opts.Interval
	if interval <= 0 {
		interval = DefaultInterval
	}
	c.pace = newPacer(c.clock, interval)
	return c
}

// reportInvalid passes a session rejection to OnSessionInvalid and returns err.
func (c *Client) reportInvalid(err error) error {
	if inv, ok := errors.AsType[*SessionInvalidError](err); ok && c.onInvalid != nil {
		c.onInvalid(inv)
	}
	return err
}

// Rotations counts d cookies Slack has offered this client.
func (c *Client) Rotations() int64 { return c.rotations.Load() }

// Interval is the pace clock's minimum spacing of request starts.
func (c *Client) Interval() time.Duration { return c.pace.interval }

// Mode says whether a method may be retried automatically.
type Mode int

const (
	// Read methods are retried on connection errors, 5xx, and 429.
	Read Mode = iota + 1
	// Mutation methods are sent once; an uncertain outcome is AmbiguousError.
	Mutation
)

// envelope is the part of every Slack reply the client interprets.
type envelope struct {
	OK    *bool  `json:"ok"`
	Error string `json:"error"`
}

// Call sends one Slack method and returns the raw reply body of an ok:true
// response. params must not carry the token; the client adds it.
func (c *Client) Call(ctx context.Context, method string, mode Mode, params url.Values) (json.RawMessage, error) {
	return c.do(ctx, method, mode, params)
}

// callInto decodes an ok:true reply into out and returns the raw body.
func (c *Client) callInto(ctx context.Context, method string, params url.Values, out any) (json.RawMessage, error) {
	raw, err := c.do(ctx, method, Read, params)
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return nil, &TransportError{Method: method, Status: http.StatusOK, Reason: "reply does not match the expected shape", Err: stripJSONDetail(err)}
	}
	return raw, nil
}

// stripJSONDetail keeps the decode error class without quoting the body.
func stripJSONDetail(err error) error {
	if typeErr, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
		return fmt.Errorf("field %s: cannot decode %s into %s", typeErr.Field, typeErr.Value, typeErr.Type)
	}
	if syntaxErr, ok := errors.AsType[*json.SyntaxError](err); ok {
		return fmt.Errorf("invalid JSON at offset %d", syntaxErr.Offset)
	}
	return errors.New("invalid reply")
}

var workspaceHost = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*\.slack\.com$`)

func (c *Client) endpoint(s Session, method string) (string, error) {
	origin, err := c.origin(s)
	if err != nil {
		return "", err
	}
	return origin + "/api/" + method, nil
}

func (c *Client) origin(s Session) (string, error) {
	if c.baseURL != "" {
		return c.baseURL, nil
	}
	if !IsWorkspaceHost(s.Workspace) {
		return "", fmt.Errorf("slackapi: workspace %q is not a *.slack.com host; credentials are only sent to Slack", s.Workspace)
	}
	return "https://" + s.Workspace, nil
}

// IsWorkspaceHost reports whether host is a *.slack.com name the client may
// send credentials to.
func IsWorkspaceHost(host string) bool { return workspaceHost.MatchString(host) }

// attempt is one HTTP exchange. wrote reports whether any request byte may
// have reached the server, which decides ambiguity for mutations.
type attempt struct {
	status     int
	retryAfter time.Duration
	hasRetry   bool
	limit      time.Duration // wait pushed onto the pace clock for a 429
	body       []byte
	wrote      bool
	err        error
}

func (c *Client) send(ctx context.Context, endpoint string, s Session, method string, params url.Values) attempt {
	form := url.Values{}
	maps.Copy(form, params)
	form.Set("token", s.XOXC)
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	var wrote atomic.Bool
	ctx = withWroteTrace(ctx, &wrote)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return attempt{err: err}
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Cookie", "d="+url.QueryEscape(s.XOXD))
	resp, err := c.http.Do(req)
	if err != nil {
		return attempt{wrote: wrote.Load(), err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	c.checkRotation(resp, s, method)
	a := attempt{status: resp.StatusCode, wrote: true}
	a.retryAfter, a.hasRetry = parseRetryAfter(resp.Header.Get("Retry-After"), c.clock.Now())
	if resp.StatusCode == http.StatusTooManyRequests {
		// Push on headers: a slow or broken body must not delay other callers.
		a.limit = c.limit(method, a.retryAfter, a.hasRetry)
		return a
	}
	a.body, a.err = io.ReadAll(io.LimitReader(resp.Body, maxBody))
	return a
}

// maxBody caps one reply; a 999-message history page is a few MB.
const maxBody = 64 << 20

func (c *Client) checkRotation(resp *http.Response, s Session, method string) {
	for _, ck := range resp.Cookies() {
		if ck.Name != "d" || ck.Value == "" || ck.MaxAge < 0 {
			continue
		}
		value, err := url.QueryUnescape(ck.Value)
		if err != nil || value == s.XOXD {
			continue
		}
		c.rotations.Add(1)
		c.log.Info("slack set a new d cookie", "method", method, "generation", s.Generation)
		if c.onRotation != nil {
			c.onRotation(Rotation{Method: method, Generation: s.Generation, XOXD: value, Expires: ck.Expires})
		}
	}
}

// decode turns an HTTP 200 body into the raw reply or a Slack error.
func decode(method string, s Session, body []byte) (json.RawMessage, error) {
	var env envelope
	if err := json.Unmarshal(body, &env); err != nil {
		return nil, &TransportError{Method: method, Status: http.StatusOK, Reason: "reply is not a Slack JSON envelope", Err: stripJSONDetail(err)}
	}
	if env.OK == nil {
		return nil, &TransportError{Method: method, Status: http.StatusOK, Reason: "reply has no ok field"}
	}
	if *env.OK {
		return json.RawMessage(bytes.TrimSpace(body)), nil
	}
	code := env.Error
	if code == "" {
		code = "unknown_error"
	}
	if sessionCodes[code] {
		return nil, &SessionInvalidError{Method: method, Code: code, Generation: s.Generation}
	}
	return nil, &SlackError{Method: method, Code: code}
}
