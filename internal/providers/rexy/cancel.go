package rexy

import (
	"context"
	"fmt"

	"kingdom/internal/providers/provider"
)

type activeTurn struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func (e *Executor) trackTurn(ctx context.Context, attemptID string) (context.Context, func(), error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if _, exists := e.active[attemptID]; exists {
		return nil, nil, fmt.Errorf("Rexy attempt %q is already executing", attemptID)
	}
	turnCtx, cancel := context.WithCancel(ctx)
	turn := activeTurn{cancel: cancel, done: make(chan struct{})}
	e.active[attemptID] = turn
	finish := func() {
		cancel()
		e.mu.Lock()
		defer e.mu.Unlock()
		delete(e.active, attemptID)
		close(turn.done)
	}
	return turnCtx, finish, nil
}

// Cancel waits for the local worker to return; it cannot attest to remote cancellation.
func (e *Executor) Cancel(ctx context.Context, attemptID string) error {
	e.mu.Lock()
	turn, found := e.active[attemptID]
	e.mu.Unlock()
	if !found {
		return &provider.AttemptNotFoundError{AttemptID: attemptID}
	}
	turn.cancel()
	select {
	case <-turn.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
