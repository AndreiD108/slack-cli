package slackapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
)

// WebTokenMethod names the /ssb/redirect page load in errors and logs.
const WebTokenMethod = "ssb/redirect"

// WebToken is what Slack's web-client page gives a d cookie: the workspace's
// xoxc token and, when the page names it, the team id.
type WebToken struct {
	XOXC   string
	TeamID string
}

var (
	apiTokenPattern = regexp.MustCompile(`"api_token":"(xoxc-[^"\\]+)"`)
	teamIDPattern   = regexp.MustCompile(`"team_id":"(T[A-Z0-9]+)"`)
)

// maxPage caps the redirect page; live pages are under 1 MB.
const maxPage = 16 << 20

// WebToken loads /ssb/redirect with only the session's d cookie and extracts
// the xoxc token; Session.XOXC is not used. One attempt under the pace clock.
// Slack answers a rejected cookie with a redirect to sign-in, reported as
// SessionInvalidError with code cookie_rejected.
func (c *Client) WebToken(ctx context.Context) (*WebToken, error) {
	s, err := c.creds.Session(ctx)
	if err != nil {
		return nil, fmt.Errorf("slackapi: %s: credentials: %w", WebTokenMethod, err)
	}
	origin, err := c.origin(s)
	if err != nil {
		return nil, err
	}
	if err := c.pace.wait(ctx); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/"+WebTokenMethod, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Cookie", "d="+url.QueryEscape(s.XOXD))
	resp, err := c.http.Do(req)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
			return nil, ctxErr
		}
		return nil, &TransportError{Method: WebTokenMethod, Reason: "connection failed", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	c.log.Debug("slack request", "method", WebTokenMethod, "status", resp.StatusCode)

	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, c.reportInvalid(&SessionInvalidError{Method: WebTokenMethod, Code: "cookie_rejected", Generation: s.Generation})
	case resp.StatusCode == http.StatusTooManyRequests:
		after, has := parseRetryAfter(resp.Header.Get("Retry-After"), c.clock.Now())
		return nil, &RateLimitedError{Method: WebTokenMethod, RetryAfter: c.limit(WebTokenMethod, after, has)}
	case resp.StatusCode != http.StatusOK:
		return nil, &TransportError{Method: WebTokenMethod, Status: resp.StatusCode, Reason: "unexpected HTTP status"}
	}
	page, err := io.ReadAll(io.LimitReader(resp.Body, maxPage))
	if err != nil {
		return nil, &TransportError{Method: WebTokenMethod, Status: resp.StatusCode, Reason: "page read failed", Err: err}
	}
	token := apiTokenPattern.FindSubmatch(page)
	if token == nil {
		return nil, &TransportError{Method: WebTokenMethod, Status: resp.StatusCode, Reason: "page has no xoxc api_token"}
	}
	out := &WebToken{XOXC: string(token[1])}
	if team := teamIDPattern.FindSubmatch(page); team != nil {
		out.TeamID = string(team[1])
	}
	return out, nil
}
