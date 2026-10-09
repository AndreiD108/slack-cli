package harness

import (
	"context"
	"fmt"
	"sync"
)

// Stack holds cleanups in creation order and runs them in reverse.
type Stack struct {
	mu    sync.Mutex
	steps []step
}

type step struct {
	name string
	fn   func(context.Context) error
}

// Add registers fn right after the resource it removes was created.
func (s *Stack) Add(name string, fn func(context.Context) error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.steps = append(s.steps, step{name: name, fn: fn})
}

// Run empties the stack, newest first. Every step runs even when an earlier
// one fails or panics; the failures come back in run order.
func (s *Stack) Run(ctx context.Context) []error {
	s.mu.Lock()
	steps := s.steps
	s.steps = nil
	s.mu.Unlock()

	var failures []error
	for i := len(steps) - 1; i >= 0; i-- {
		if err := runStep(ctx, steps[i]); err != nil {
			failures = append(failures, fmt.Errorf("cleanup %q: %w", steps[i].name, err))
		}
	}
	return failures
}

func runStep(ctx context.Context, st step) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("panic: %v", r)
		}
	}()
	return st.fn(ctx)
}
