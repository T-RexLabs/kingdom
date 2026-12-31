package preview

import (
	"context"
	"fmt"
)

// NotServingError is a preview that stopped or crashed instead of answering.
// Its status carries the reason and the server's output.
type NotServingError struct{ Status Status }

func (e *NotServingError) Error() string {
	if e.Status.Reason == "" {
		return fmt.Sprintf("the preview is %s", e.Status.State)
	}
	return fmt.Sprintf("the preview is %s: %s", e.Status.State, e.Status.Reason)
}

// Serve returns once the run's preview answers at its URL, for an agent that
// opens the app. Unlike a page someone opens at the front, it starts a
// preview that is stopped, paused or crashed: an agent opening the app asks
// for it to run. It starts the preview at most once, so a server that
// crashes again comes back as a *NotServingError for the agent to fix.
func (m *Manager) Serve(ctx context.Context, runID string) (Status, error) {
	started := false
	for {
		p, err := m.preview(runID)
		if err != nil {
			return Status{}, err
		}
		p.mu.Lock()
		state, changed := p.state, p.changed
		serving := state == StateReady && p.server != nil && p.server.address != ""
		p.mu.Unlock()
		switch {
		case serving:
			return m.Status(runID), nil
		case state == StateStarting || state == StateInstalling:
			select {
			case <-changed:
			case <-ctx.Done():
				return Status{}, ctx.Err()
			}
		case !started:
			started = true
			if _, err := m.Start(ctx, runID); err != nil {
				return Status{}, err
			}
		default:
			return Status{}, &NotServingError{Status: m.Status(runID)}
		}
	}
}
