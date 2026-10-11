package session

import (
	"context"
	"sync"
)

// RegisterLocal adds a service independent of Slack sync and credential expiry.
// Removal, binding changes, purge and shutdown still cancel and drain it.
func (m *Manager) RegisterLocal(name string, s Service) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.localServices = append(m.localServices, namedService{name: name, run: s})
}

func (r *Runtime) startLocal(base context.Context, services []namedService, onExit func(string, error)) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.localRunning || r.blocked != nil || len(services) == 0 {
		return
	}
	ctx, cancel := context.WithCancel(base)
	prev, done := r.localDone, make(chan struct{})
	r.localRunning, r.localStop, r.localDone = true, cancel, done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		var wg sync.WaitGroup
		for _, s := range services {
			wg.Go(func() { onExit(s.name, s.run(ctx, r)) })
		}
		wg.Wait()
	}()
}
