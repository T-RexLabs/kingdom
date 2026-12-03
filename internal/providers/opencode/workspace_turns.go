package opencode

import (
	"context"
	"fmt"
	"sync"
)

type turnHolder int

const (
	fileTools turnHolder = iota
	shellCommands
)

// workspaceTurns keeps a request's file tools and shell commands apart. A
// command can replace a checked path with a link, so a check only holds while
// no command runs. Calls of the same kind still run side by side.
type workspaceTurns struct {
	mu     sync.Mutex
	holder turnHolder
	active int
	// changed is closed when waiting calls should look again.
	changed chan struct{}
	// unproved means a command may still be running, so files stay closed.
	unproved bool
}

func (t *workspaceTurns) take(ctx context.Context, holder turnHolder) error {
	for {
		t.mu.Lock()
		if t.unproved && holder == fileTools {
			t.mu.Unlock()
			return fmt.Errorf("file tools are unavailable because a command could not be proved stopped")
		}
		if t.active == 0 {
			t.holder, t.changed = holder, make(chan struct{})
		}
		if t.holder == holder {
			t.active++
			t.mu.Unlock()
			return nil
		}
		changed := t.changed
		t.mu.Unlock()
		select {
		case <-changed:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (t *workspaceTurns) leave() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.active--
	if t.active == 0 {
		close(t.changed)
	}
}

// abandon keeps a command's turn because it may still be running.
func (t *workspaceTurns) abandon() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if !t.unproved {
		t.unproved = true
		close(t.changed)
	}
}
