package inbox

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/AndreiD108/slack-cli/internal/auth"
	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Webhook holds one approved destination and its transient outstanding delivery.
type Webhook struct {
	wire.InboxWebhook
	Generation string
	Secret     []byte
	Payload    []byte
}

// ValidateWebhook checks configuration without opening secrets or the archive.
func ValidateWebhook(op string, q wire.InboxWebhookRequest) error {
	bad := func() error {
		return failure.New(failure.Usage, "invalid webhook settings", "see `slack-cli inbox webhook "+op+" --help`")
	}
	if !namePattern.MatchString(q.Name) {
		return bad()
	}
	switch op {
	case "set":
		u, err := url.Parse(q.URL)
		if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.Opaque != "" {
			return bad()
		}
		if u.Scheme != "https" && (u.Scheme != "http" || !loopback(u.Hostname())) {
			return bad()
		}
		if q.BatchSize < 1 || q.BatchSize > wire.MaxLimit || q.MaxWaitSeconds < 1 || int64(q.MaxWaitSeconds) > int64((1<<63-1)/time.Second) {
			return bad()
		}
		for _, ch := range q.Bearer {
			if ch < 33 || ch > 126 {
				return bad()
			}
		}
	case "remove", "pause", "resume":
		if q.URL != "" || q.Bearer != "" || q.BatchSize != 0 || q.MaxWaitSeconds != 0 {
			return bad()
		}
	default:
		return bad()
	}
	return nil
}

func loopback(host string) bool {
	return strings.EqualFold(host, "localhost") || net.ParseIP(host).IsLoopback()
}

func secretBinding(v Inbox) string {
	b, _ := json.Marshal(struct {
		Identity store.JournalIdentity
		Name     string
	}{v.Position.JournalIdentity, v.Name})
	return string(b)
}

// ConfigureWebhook changes delivery ownership after the route verifies consent for set.
func (s *Service) ConfigureWebhook(ctx context.Context, scope store.Scope, user, op string, q wire.InboxWebhookRequest) (wire.InboxReply, error) {
	var reply wire.InboxReply
	if err := ValidateWebhook(op, q); err != nil {
		return reply, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	err := s.withInbox(ctx, scope, user, q.Name, func(t *store.TeamTx, v Inbox) error {
		switch op {
		case "set":
			var secret []byte
			if q.Bearer != "" {
				var err error
				secret, err = auth.SealSecret(ctx, secretBinding(v), []byte(q.Bearer))
				if err != nil {
					return failure.New(failure.Internal, "cannot encrypt webhook authentication", "ask the human to check local credential storage before retrying `slack-cli inbox webhook set`")
				}
			}
			w := v.Webhook
			if w == nil {
				w = &Webhook{}
			}
			w.URL, w.BatchSize, w.MaxWaitSeconds = q.URL, q.BatchSize, q.MaxWaitSeconds
			w.Paused, w.Authenticated, w.Secret = false, len(secret) > 0, secret
			w.Generation = rand.Text()
			v.Webhook = w
			if err := SetDeliveryMode(t, v, "webhook"); err != nil {
				return err
			}
		case "remove":
			if err := SetDeliveryMode(t, v, "manual"); err != nil {
				return err
			}
			v.Webhook = nil
		case "pause", "resume":
			if v.Webhook == nil {
				return failure.New(failure.Conflict, "inbox has no webhook", "configure one with `slack-cli inbox webhook set`")
			}
			v.Webhook.Paused = op == "pause"
			v.Webhook.Generation = rand.Text()
		}
		if err := saveWebhook(t, v); err != nil {
			return err
		}
		b, err := t.Journal(user)
		if err != nil {
			return err
		}
		rows, err := Inboxes(t, b.Head.JournalIdentity, q.Name)
		if err == nil {
			reply.Inbox = item(rows[0], b)
		}
		return err
	})
	if err == nil {
		s.cancelLocked(scope, user, q.Name)
		s.signalLocked()
	}
	return reply, err
}

func saveWebhook(t *store.TeamTx, v Inbox) error {
	var data any
	state := "idle"
	if v.Pending != nil {
		state = "pending"
	}
	if v.Webhook != nil {
		b, err := json.Marshal(v.Webhook)
		if err != nil {
			return err
		}
		data = string(b)
		if v.Webhook.Paused {
			state = "paused"
		} else if v.Webhook.LastFailure != "" {
			state = "retrying"
		}
	}
	result, err := t.SQL().ExecContext(t.Context(), `UPDATE inboxes SET webhook_json=?,delivery_state=? WHERE team_id=? AND user_id=? AND name=? AND generation=?`, data, state, t.Team(), v.Position.UserID, v.Name, v.Generation)
	return inboxChanged(result, err)
}

func resetWebhook(t *store.TeamTx, v Inbox) error {
	if v.Webhook == nil {
		return nil
	}
	v.Webhook.Generation = rand.Text()
	v.Webhook.Payload = nil
	v.Webhook.AttemptCount = 0
	v.Webhook.NextRetryAt = nil
	v.Webhook.LastFailure = ""
	v.Webhook.LastDeliveredAt = nil
	v.Pending = nil
	return saveWebhook(t, v)
}
