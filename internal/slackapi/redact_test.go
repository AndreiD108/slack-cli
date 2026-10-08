package slackapi

import (
	"bytes"
	"errors"
	"log/slog"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedact(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"xoxc":            {"token=" + testXOXC + "&x=1", "token=xox?-[redacted]&x=1"},
		"xoxd raw":        {"value " + testXOXD + " end", "value xox?-[redacted] end"},
		"xoxd encoded":    {"d=" + url.QueryEscape(testXOXD), "d=[redacted]"},
		"xoxp in json":    {`{"t":"xoxp-1-2-3"}`, `{"t":"xox?-[redacted]"}`},
		"cookie header":   {"Cookie: d=abc; d-s=123", "Cookie: [redacted]"},
		"set-cookie":      {"Set-Cookie: d=abc; Path=/", "Set-Cookie: [redacted]"},
		"d-s cookie":      {"got d-s=1791502514;", "got d-s=[redacted];"},
		"file url":        {"see https://files.slack.com/files-pri/T1-F1/a.png?t=xoxe-1 now", "see [file-url] now"},
		"files-edge url":  {"https://files-edge.slack.com/x/y.pdf", "[file-url]"},
		"slack-files url": {"https://slack-files.com/T1-F1-abc", "[file-url]"},
		"ordinary words":  {"id=C123 dataset=d1 conversations.history", "id=C123 dataset=d1 conversations.history"},
		"workspace url":   {"https://acme.slack.com/api/users.list", "https://acme.slack.com/api/users.list"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, Redact(tc.in))
		})
	}
}

func TestRedactingLoggerScrubsEveryLine(t *testing.T) {
	var buf bytes.Buffer
	log := newRedactingLogger(slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	log = log.With("cookie", "d=raw", "ws", "acme.slack.com")
	log.Info("call with "+testXOXC,
		"text", "secret message words",
		"body", `{"text":"hello"}`,
		"err", errors.New("failed: "+testXOXD),
		slog.Group("req", "url", "https://files.slack.com/files-pri/T-F/x", "Token", "xoxc-9"),
		"n", 3,
	)
	out := buf.String()
	for _, secret := range []string{testXOXC, testXOXD, "secret message words", "hello", "files-pri", "xoxc-9", "d=raw"} {
		assert.NotContains(t, out, secret)
	}
	assert.Contains(t, out, `"ws":"acme.slack.com"`)
	assert.Contains(t, out, `"n":3`)
}

func TestNilLoggerDiscards(t *testing.T) {
	require.NotPanics(t, func() { newRedactingLogger(nil).Info("x") })
}

func TestErrorStringsAreRedacted(t *testing.T) {
	cause := errors.New(`Post "https://acme.slack.com/api/x": cookie d=` + url.QueryEscape(testXOXD) + " " + testXOXC)
	for _, err := range []error{
		&TransportError{Method: "x", Reason: "connection failed", Err: cause},
		&AmbiguousError{Method: "x", Err: cause},
	} {
		msg := err.Error()
		assert.NotContains(t, msg, "xoxd-")
		assert.NotContains(t, msg, testXOXC)
		assert.ErrorIs(t, err, cause, "the raw cause stays reachable for classification")
	}
}

func TestRequestLogsCarryNoSecretsOrContent(t *testing.T) {
	const text = "quarterly numbers are bad"
	body := `{"ok":true,"messages":[{"ts":"1.0","text":"` + text + `","files":[{"url_private":"https://files.slack.com/files-pri/T-F/a"}]}]}`
	sc := &script{steps: []step{{status: 503}, reply(body)}}
	c, _, logs := newTestClient(t, sc, nil)
	_, err := c.History(t.Context(), HistoryParams{Channel: "C1"})
	require.NoError(t, err)
	out := logs.String()
	assert.Contains(t, out, "slack request")
	assert.Contains(t, out, "retrying slack read")
	for _, secret := range []string{testXOXC, "xoxd-", url.QueryEscape(testXOXD), text, "files-pri"} {
		assert.NotContains(t, out, secret)
	}
}
