package rexy

import (
	"context"
	"fmt"
	"sync"

	"kingdom/internal/providers/provider"
)

type activeTurn struct {
	cancel   context.CancelFunc
	done     chan struct{}
	drainErr error
}

type activeTurns struct {
	mu     sync.Mutex
	active map[string]*activeTurn
}

func (e *activeTurns) trackTurn(ctx context.Context, attemptID string) (context.Context, func(error), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.active[attemptID]; exists {
		return nil, nil, fmt.Errorf("Rexy attempt %q is already executing", attemptID)
	}
	turnCtx, cancel := context.WithCancel(ctx)
	turn := &activeTurn{cancel: cancel, done: make(chan struct{})}
	if e.active == nil {
		e.active = make(map[string]*activeTurn)
	}
	e.active[attemptID] = turn
	finish := func(drainErr error) {
		cancel()
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.active, attemptID)
		turn.drainErr = drainErr
		close(turn.done)
	}
	return turnCtx, finish, nil
}

// Cancel waits for the local worker and reports any missing resource proof it
// observed. An absent worker still requires the caller's durable settlement checks.
func (e *activeTurns) Cancel(ctx context.Context, attemptID string) error {
	e.mu.Lock()
	turn, found := e.active[attemptID]
	e.mu.Unlock()
	if !found {
		return &provider.AttemptNotFoundError{AttemptID: attemptID}
	}
	turn.cancel()
	select {
	case <-turn.done:
		return turn.drainErr
	case <-ctx.Done():
		return ctx.Err()
	}
}
