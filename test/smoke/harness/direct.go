package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/url"
	"sync"

	"github.com/AndreiD108/slack-cli/internal/slackapi"
)

// direct is a Slack client of the run's cookie outside the daemon: its xoxc
// token is read from Slack's web client page on first use.
type direct struct {
	workspace string
	xoxd      string

	mu   sync.Mutex
	xoxc string
}

func (d *direct) Session(context.Context) (slackapi.Session, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slackapi.Session{Workspace: d.workspace, XOXC: d.xoxc, XOXD: d.xoxd, Generation: 1}, nil
}

// DirectSlackCall sends one Slack mutation with the run's cookie while the
// daemon is stopped, for changes the daemon must not see live. It paces
// itself apart from the daemon's client, so use it only between StopDaemon
// and StartDaemon. It returns Slack's raw reply.
func (h *Harness) DirectSlackCall(ctx context.Context, method string, params map[string]string) (json.RawMessage, error) {
	return h.directSlack(ctx, method, slackapi.Mutation, params)
}

// DirectSlackRead observes native delivery while the daemon is stopped.
func (h *Harness) DirectSlackRead(ctx context.Context, method string, params map[string]string) (json.RawMessage, error) {
	return h.directSlack(ctx, method, slackapi.Read, params)
}

func (h *Harness) directSlack(ctx context.Context, method string, mode slackapi.Mode, params map[string]string) (json.RawMessage, error) {
	if h.direct == nil {
		h.direct = &direct{workspace: h.Workspace, xoxd: h.xoxd}
	}
	c := slackapi.New(slackapi.Options{Credentials: h.direct, Logger: slog.New(slog.DiscardHandler)})
	if h.direct.xoxc == "" {
		tok, err := c.WebToken(ctx)
		if err != nil {
			return nil, fmt.Errorf("direct slack call %s: web token: %s", method, h.Redact(err.Error()))
		}
		h.direct.mu.Lock()
		h.direct.xoxc = tok.XOXC
		h.direct.mu.Unlock()
	}
	form := url.Values{}
	for k, v := range params {
		form.Set(k, v)
	}
	raw, err := c.Call(ctx, method, mode, form)
	if err != nil {
		return nil, fmt.Errorf("direct slack call %s: %s", method, h.Redact(err.Error()))
	}
	return raw, nil
}
