package slackapi

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
)

// webSocketURL is client.getWebSocketURL's reply. The URLs carry no query:
// the client adds the token and routing context.
type webSocketURL struct {
	Primary        string `json:"primary_websocket_url"`
	Fallback       string `json:"fallback_websocket_url"`
	RoutingContext string `json:"routing_context"`
}

// WebSocketDial asks client.getWebSocketURL where the login's websocket is
// and returns the dial URL and handshake header for it. Both carry
// credentials: never log them.
func (c *Client) WebSocketDial(ctx context.Context) (string, http.Header, error) {
	var ws webSocketURL
	if _, err := c.callInto(ctx, "client.getWebSocketURL", url.Values{}, &ws); err != nil {
		return "", nil, err
	}
	if ws.Primary == "" {
		return "", nil, &TransportError{Method: "client.getWebSocketURL", Status: http.StatusOK, Reason: "reply has no primary_websocket_url"}
	}
	return c.WebSocketHandshake(ctx, ws.Primary, url.Values{
		"gateway_server":       {ws.RoutingContext},
		"slack_client":         {"desktop"},
		"batch_presence_aware": {"1"},
	})
}

// WebSocketHandshake returns raw with the session token and extra added to
// its query, and the header carrying the session cookie. Credentials go only
// to a wss://*.slack.com URL, unless the client was built with a test
// BaseURL.
func (c *Client) WebSocketHandshake(ctx context.Context, raw string, extra url.Values) (string, http.Header, error) {
	s, err := c.creds.Session(ctx)
	if err != nil {
		return "", nil, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", nil, fmt.Errorf("slackapi: websocket URL does not parse")
	}
	if c.baseURL == "" && (u.Scheme != "wss" || !IsWorkspaceHost(u.Hostname())) {
		return "", nil, fmt.Errorf("slackapi: websocket host %q is not a wss://*.slack.com URL; credentials are only sent to Slack", u.Host)
	}
	q := u.Query()
	for k, v := range extra {
		q[k] = v
	}
	q.Set("token", s.XOXC)
	u.RawQuery = q.Encode()
	h := http.Header{}
	h.Set("Cookie", "d="+url.QueryEscape(s.XOXD))
	h.Set("Origin", "https://app.slack.com")
	return u.String(), h, nil
}
