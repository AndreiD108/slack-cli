package inbox

import (
	"context"
	"sync"
	"time"

	"github.com/AndreiD108/slack-cli/internal/store"
)

type deliveryKey struct{ team, user, name string }

func (s *Service) cancelLocked(scope store.Scope, user, name string) {
	if cancel := s.active[deliveryKey{scope.TeamID, user, name}]; cancel != nil {
		cancel()
	}
}

func (s *Service) signalLocked() {
	if s.wake != nil {
		close(s.wake)
	}
	s.wake = make(chan struct{})
}

// Run delivers this bound identity's retained backlog, independent of Slack sync.
func (s *Service) Run(ctx context.Context, scope store.Scope, user string, render RenderDelivery) error {
	ctx, cancelRun := context.WithCancel(ctx)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancelRun()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		changed := s.Store.JournalChanged()
		s.mu.Lock()
		if s.wake == nil {
			s.wake = make(chan struct{})
		}
		wake := s.wake
		s.mu.Unlock()
		var rows []Inbox
		err := s.Store.WriteTeam(ctx, scope, func(t *store.TeamTx) error {
			b, err := t.Journal(user)
			if err != nil {
				return err
			}
			rows, err = Inboxes(t, b.Head.JournalIdentity, "")
			return err
		})
		if err != nil {
			return err
		}
		for _, v := range rows {
			if v.Webhook == nil || v.Webhook.Paused || (v.Webhook.NextRetryAt != nil && s.now().Before(*v.Webhook.NextRetryAt)) {
				continue
			}
			key := deliveryKey{scope.TeamID, user, v.Name}
			s.mu.Lock()
			if s.active == nil {
				s.active = map[deliveryKey]context.CancelFunc{}
			}
			if s.active[key] == nil {
				job, cancel := context.WithCancel(ctx)
				s.active[key] = cancel
				wg.Go(func() {
					defer func() {
						cancel()
						s.mu.Lock()
						delete(s.active, key)
						s.mu.Unlock()
					}()
					s.deliver(job, scope, user, v.Name, render)
				})
			}
			s.mu.Unlock()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-wake:
		case <-ticker.C:
		}
	}
}
