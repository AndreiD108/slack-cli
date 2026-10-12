// Package inbox owns local subscriptions over the permanent change journal.
package inbox

import (
	"context"
	"crypto/rand"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/failure"
	"github.com/AndreiD108/slack-cli/internal/ipc/wire"
	"github.com/AndreiD108/slack-cli/internal/store"
)

// Service manages subscriptions without calling Slack.
type Service struct {
	Store  *store.Store
	Now    func() time.Time
	Random func() float64
	mu     sync.Mutex
	active map[deliveryKey]context.CancelFunc
	wake   chan struct{}
}

var (
	namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,127}$`)
	allTypes    = []store.JournalKind{store.MessageCreated, store.MessageEdited, store.MessageDeleted, store.ReactionAdded, store.ReactionRemoved}
)

// Validate checks the public management input before opening a transaction.
func Validate(op string, q wire.InboxRequest) error {
	if op != "list" && !namePattern.MatchString(q.Name) {
		return usage("inbox name must be 1–128 letters, digits, dots, underscores or hyphens, starting with a letter or digit")
	}
	if q.Since != "" && q.Cursor != "" {
		return usage("--since and --cursor are mutually exclusive")
	}
	if op != "read" && q.Limit != 0 {
		return usage("only read accepts a limit")
	}
	if op == "ack" {
		if q.Cursor == "" || q.Since != "" || q.EventTypes != nil {
			return usage("ack requires only a name and acknowledgement cursor")
		}
		return nil
	}
	if op != "create" && op != "reset" && (q.Since != "" || q.Cursor != "") {
		return usage("only create and reset accept a start")
	}
	if op != "create" && op != "update" && q.EventTypes != nil {
		return usage("only create and update accept event types")
	}
	if op == "update" && q.EventTypes == nil {
		return usage("update requires --event-type")
	}
	if q.EventTypes != nil {
		_, err := selection(q.EventTypes)
		return err
	}
	return nil
}

func selection(input []string) ([]store.JournalKind, error) {
	if input == nil {
		return append([]store.JournalKind(nil), allTypes...), nil
	}
	if len(input) == 0 {
		return nil, usage("event selection cannot be empty")
	}
	selected := map[store.JournalKind]bool{}
	for _, s := range input {
		k := store.JournalKind(s)
		known := false
		for _, v := range allTypes {
			if k == v {
				known = true
				break
			}
		}
		if !known {
			return nil, usage("unknown event type: " + s)
		}
		selected[k] = true
	}
	out := []store.JournalKind{}
	for _, k := range allTypes {
		if selected[k] {
			out = append(out, k)
		}
	}
	return out, nil
}

// Manage resolves starts and changes state in the same archive transaction.
func (s *Service) Manage(ctx context.Context, scope store.Scope, user, op string, q wire.InboxRequest) (any, error) {
	switch op {
	case "list", "get", "create", "update", "reset", "delete":
	default:
		return nil, usage("unknown inbox operation")
	}
	if err := Validate(op, q); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	var reply any
	err := s.Store.WriteTeam(ctx, scope, func(t *store.TeamTx) error {
		b, err := t.Journal(user)
		if err != nil {
			return err
		}
		b.StartedAt = b.StartedAt.UTC()
		rows, err := Inboxes(t, b.Head.JournalIdentity, q.Name)
		if err != nil {
			return err
		}
		if op == "list" {
			items := make([]wire.Inbox, 0, len(rows))
			for _, v := range rows {
				items = append(items, item(v, b))
			}
			reply = wire.InboxesReply{Items: items}
			return nil
		}
		if op == "create" {
			if len(rows) != 0 {
				return failure.New(failure.Conflict, "inbox already exists", "inspect it with `slack-cli inbox get "+q.Name+"`; use inbox reset to change progress")
			}
			p, start, err := start(t, b, q)
			if err != nil {
				return err
			}
			kinds, err := selection(q.EventTypes)
			if err != nil {
				return err
			}
			err = CreateInbox(t, Inbox{Name: q.Name, Generation: rand.Text(), Position: p, StartSequence: p.Sequence, Start: start, EventTypes: kinds})
			if err != nil {
				return err
			}
		} else {
			if len(rows) == 0 {
				return ErrInboxNotFound
			}
			v := rows[0]
			switch op {
			case "get":
				reply = wire.InboxReply{Inbox: item(v, b)}
				return nil
			case "update":
				v.EventTypes, err = selection(q.EventTypes)
				if err == nil {
					err = ConfigureInbox(t, v)
				}
			case "reset":
				previous := v.Generation
				v.Generation = rand.Text()
				v.Position, v.Start, err = start(t, b, q)
				v.StartSequence = v.Position.Sequence
				if err == nil {
					err = ResetInbox(t, v, previous)
				}
			case "delete":
				err = DeleteInbox(t, v)
				if err == nil {
					reply = wire.InboxDeleted{Name: q.Name, Deleted: true}
				}
				return err
			}
			if err != nil {
				return err
			}
		}
		rows, err = Inboxes(t, b.Head.JournalIdentity, q.Name)
		if err != nil {
			return err
		}
		reply = wire.InboxReply{Inbox: item(rows[0], b)}
		return nil
	})
	if errors.Is(err, ErrInboxNotFound) {
		err = failure.New(failure.NotFound, "inbox not found", "run `slack-cli inbox list` with the intended --login, or create the inbox")
	}
	if errors.Is(err, store.ErrJournalIdentity) || errors.Is(err, store.ErrStaleGeneration) || errors.Is(err, store.ErrUnbound) {
		err = failure.New(failure.Conflict, "archive identity changed", "select the intended --login and rerun `slack-cli inbox list`")
	}
	if err == nil && op != "list" && op != "get" {
		if op == "reset" || op == "delete" {
			s.cancelLocked(scope, user, q.Name)
		}
		s.signalLocked()
	}
	return reply, err
}
