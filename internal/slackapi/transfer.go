package slackapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"net/url"
	"strings"
)

// ErrLoginPage means Slack answered a file request with its sign-in page or
// a redirect to it instead of the file: the session may be dead, or the
// login may not reach the file.
var ErrLoginPage = errors.New("slackapi: Slack served its sign-in page instead of the file")

// UploadBytes sends one file's bytes to an upload URL from UploadURL, as the
// multipart field "file". A failure leaves nothing visible in Slack: the
// file is shared only by CompleteUpload.
func (c *Client) UploadBytes(ctx context.Context, uploadURL, filename string, body io.Reader, size int64) error {
	const method = "files.upload_bytes"
	s, target, err := c.transferTarget(ctx, method, uploadURL)
	if err != nil {
		return err
	}
	head, tail, contentType := multipartFrame(filename)
	if err := c.pace.wait(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target, io.MultiReader(strings.NewReader(head), body, strings.NewReader(tail)))
	if err != nil {
		return err
	}
	req.ContentLength = int64(len(head)) + size + int64(len(tail))
	req.Header.Set("Content-Type", contentType)
	c.authorize(req, s)
	resp, err := c.http.Do(req)
	if err != nil {
		return &TransportError{Method: method, Reason: "upload failed", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return &TransportError{Method: method, Status: resp.StatusCode, Reason: "upload refused"}
	}
	return nil
}

// multipartFrame returns the multipart text around a "file" field's bytes.
func multipartFrame(filename string) (head, tail, contentType string) {
	var b strings.Builder
	mw := multipart.NewWriter(&b)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", fmt.Sprintf(`form-data; name="file"; filename=%q`, strings.ReplaceAll(filename, `"`, "_")))
	h.Set("Content-Type", "application/octet-stream")
	_, _ = mw.CreatePart(h)
	head = b.String()
	b.Reset()
	_ = mw.Close()
	return head, b.String(), mw.FormDataContentType()
}

// Downloaded describes a file body Download wrote.
type Downloaded struct {
	ContentType string
	Bytes       int64
}

// Download GETs a file URL (url_private or url_private_download) with the
// session and copies the body to w. A redirect is ErrLoginPage; a 404 or
// 403 is a SlackError with code file_not_found or file_forbidden.
func (c *Client) Download(ctx context.Context, fileURL string, w io.Writer) (Downloaded, error) {
	const method = "files.download"
	s, target, err := c.transferTarget(ctx, method, fileURL)
	if err != nil {
		return Downloaded{}, err
	}
	if err := c.pace.wait(ctx); err != nil {
		return Downloaded{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return Downloaded{}, err
	}
	c.authorize(req, s)
	resp, err := c.http.Do(req)
	if err != nil {
		return Downloaded{}, &TransportError{Method: method, Reason: "download failed", Err: err}
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return Downloaded{}, ErrLoginPage
	case resp.StatusCode == http.StatusNotFound:
		return Downloaded{}, &SlackError{Method: method, Code: "file_not_found"}
	case resp.StatusCode == http.StatusForbidden:
		return Downloaded{}, &SlackError{Method: method, Code: "file_forbidden"}
	case resp.StatusCode == http.StatusTooManyRequests:
		retryAfter, has := parseRetryAfter(resp.Header.Get("Retry-After"), c.clock.Now())
		return Downloaded{}, &RateLimitedError{Method: method, RetryAfter: c.limit(method, retryAfter, has)}
	case resp.StatusCode != http.StatusOK:
		return Downloaded{}, &TransportError{Method: method, Status: resp.StatusCode, Reason: "unexpected HTTP status"}
	}
	n, err := io.Copy(w, resp.Body)
	if err != nil {
		return Downloaded{}, &TransportError{Method: method, Status: resp.StatusCode, Reason: "download interrupted", Err: err}
	}
	return Downloaded{ContentType: resp.Header.Get("Content-Type"), Bytes: n}, nil
}

// transferTarget resolves the session for a file transfer and checks that
// the URL is one the session's credentials may go to: https on a *.slack.com
// host, or the test BaseURL.
func (c *Client) transferTarget(ctx context.Context, method, raw string) (Session, string, error) {
	s, err := c.creds.Session(ctx)
	if err != nil {
		return Session{}, "", fmt.Errorf("slackapi: %s: credentials: %w", method, err)
	}
	if g, ok := ctx.Value(pinKey{}).(uint64); ok && s.Generation != g {
		return Session{}, "", fmt.Errorf("slackapi: %s: %w", method, ErrSessionReplaced)
	}
	u, err := url.Parse(raw)
	if err != nil || u.User != nil {
		return Session{}, "", fmt.Errorf("slackapi: %s: file URL does not parse", method)
	}
	if c.baseURL != "" {
		if !strings.HasPrefix(raw, c.baseURL+"/") {
			return Session{}, "", fmt.Errorf("slackapi: %s: file URL is not on the test server", method)
		}
		return s, raw, nil
	}
	if u.Scheme != "https" || u.Port() != "" || !IsWorkspaceHost(u.Hostname()) {
		return Session{}, "", fmt.Errorf("slackapi: %s: file URL host %q is not https on *.slack.com; credentials are only sent to Slack", method, u.Hostname())
	}
	return s, raw, nil
}

// authorize adds the session as Slack's web client sends it to file hosts:
// the token as a bearer and the d cookie.
func (c *Client) authorize(req *http.Request, s Session) {
	req.Header.Set("Authorization", "Bearer "+s.XOXC)
	req.Header.Set("Cookie", "d="+url.QueryEscape(s.XOXD))
}
