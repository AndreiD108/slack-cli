package slackapi

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

var redactions = []struct {
	re   *regexp.Regexp
	with string
}{
	{regexp.MustCompile(`(?i)\b((?:set-)?cookie:)[^\r\n]*`), "$1 [redacted]"},
	{regexp.MustCompile(`\bxox[a-z]-[^\s"'&;,<>]+`), "xox?-[redacted]"},
	{regexp.MustCompile(`(^|[\s;"'&])(d|d-s)=[^\s;"'&]+`), "$1$2=[redacted]"},
	{regexp.MustCompile(`(?i)\bhttps?://(?:files[\w.-]*\.slack\.com|[\w.-]*slack-files\.com|[\w.-]*slack-edge\.com)/[^\s"'<>]*`), "[file-url]"},
}

// Redact removes Slack tokens, cookie values, and file URLs from s. Message
// text has no textual marker, so it is kept out of logs and errors by
// construction: bodies are never logged or quoted.
func Redact(s string) string {
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.with)
	}
	return s
}

// sensitiveKeys are log attribute keys whose values are dropped outright.
var sensitiveKeys = map[string]bool{
	"token": true, "xoxc": true, "xoxd": true, "cookie": true, "text": true,
	"body": true, "form": true, "url_private": true, "url_private_download": true,
}

// redactingHandler applies Redact to every message and string attribute and
// drops sensitive keys, so no log line from this package carries a secret.
type redactingHandler struct{ next slog.Handler }

func newRedactingLogger(l *slog.Logger) *slog.Logger {
	if l == nil {
		return slog.New(slog.DiscardHandler)
	}
	return slog.New(redactingHandler{next: l.Handler()})
}

func (h redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.next.Enabled(ctx, level)
}

func (h redactingHandler) Handle(ctx context.Context, r slog.Record) error {
	out := slog.NewRecord(r.Time, r.Level, Redact(r.Message), r.PC)
	r.Attrs(func(a slog.Attr) bool {
		out.AddAttrs(redactAttr(a))
		return true
	})
	return h.next.Handle(ctx, out)
}

func (h redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	clean := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		clean[i] = redactAttr(a)
	}
	return redactingHandler{next: h.next.WithAttrs(clean)}
}

func (h redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{next: h.next.WithGroup(name)}
}

func redactAttr(a slog.Attr) slog.Attr {
	if sensitiveKeys[strings.ToLower(a.Key)] {
		return slog.String(a.Key, "[redacted]")
	}
	v := a.Value.Resolve()
	switch v.Kind() {
	case slog.KindString:
		return slog.String(a.Key, Redact(v.String()))
	case slog.KindGroup:
		group := v.Group()
		clean := make([]any, len(group))
		for i, g := range group {
			clean[i] = redactAttr(g)
		}
		return slog.Group(a.Key, clean...)
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return slog.String(a.Key, Redact(err.Error()))
		}
		return slog.String(a.Key, Redact(v.String()))
	default:
		return slog.Attr{Key: a.Key, Value: v}
	}
}
