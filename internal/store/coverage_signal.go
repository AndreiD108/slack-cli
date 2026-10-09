package store

import "sync"

// broadcast wakes every waiter once per fire; a waiter takes the channel
// before reading state, so a fire after the read is never missed.
type broadcast struct {
	mu sync.Mutex
	ch chan struct{}
}

func (b *broadcast) wait() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch == nil {
		b.ch = make(chan struct{})
	}
	return b.ch
}

func (b *broadcast) fire() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.ch != nil {
		close(b.ch)
		b.ch = nil
	}
}

// CoverageChanged returns a channel closed after the next commit that
// changed a coverage row's state or created one. Take it before reading
// coverage, then wait on it: a change committed after the read closes it.
func (s *Store) CoverageChanged() <-chan struct{} { return s.coverage.wait() }

// MarkCoverage records that this transaction changed coverage state, so
// waiters on CoverageChanged wake after the commit. SetMembership and new
// conversations mark it themselves.
func (t *Tx) MarkCoverage() { t.coverageChanged = true }
