package harness

import (
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// bodyKeys are JSON keys whose values carry message bodies or file contents.
var bodyKeys = map[string]bool{
	"text": true, "blocks": true, "attachments": true, "files": true, "preview": true,
	"content": true, "body": true, "plain_text": true,
}

var websocketURL = regexp.MustCompile(`(?i)\bwss?://[^\s"'<>]+`)

// Redactor scrubs harness output: the run's secret values in raw and
// URL-encoded form, Slack tokens and cookies, websocket URLs, and the body
// fields of any JSON line.
type Redactor struct {
	secrets []string
}

// NewRedactor redacts the given secret values; empty values are ignored.
func NewRedactor(secrets ...string) *Redactor {
	r := &Redactor{}
	for _, s := range secrets {
		if s == "" {
			continue
		}
		escaped, _ := json.Marshal(s)
		r.secrets = append(r.secrets, s, url.QueryEscape(s), url.PathEscape(s), strings.Trim(string(escaped), `"`))
	}
	slices.SortFunc(r.secrets, func(a, b string) int { return len(b) - len(a) })
	r.secrets = slices.Compact(r.secrets)
	return r
}

// String returns s with every secret and body removed.
func (r *Redactor) String(s string) string {
	lines := strings.Split(s, "\n")
	for i, line := range lines {
		lines[i] = r.line(line)
	}
	return strings.Join(lines, "\n")
}

func (r *Redactor) line(s string) string {
	var v any
	if json.Unmarshal([]byte(s), &v) == nil {
		if b, err := json.Marshal(dropBodies(v)); err == nil {
			s = string(b)
		}
	}
	for _, secret := range r.secrets {
		s = strings.ReplaceAll(s, secret, "[secret]")
	}
	s = slackapi.Redact(s)
	return websocketURL.ReplaceAllString(s, "[websocket-url]")
}

func dropBodies(v any) any {
	switch t := v.(type) {
	case map[string]any:
		for k, child := range t {
			if bodyKeys[k] {
				t[k] = "[redacted]"
			} else {
				t[k] = dropBodies(child)
			}
		}
	case []any:
		for i, child := range t {
			t[i] = dropBodies(child)
		}
	}
	return v
}
