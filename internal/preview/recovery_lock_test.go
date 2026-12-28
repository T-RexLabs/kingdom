//go:build darwin || linux

package preview

import (
	"testing"
	"time"
)

// Letting go of an ended run's preview and listing the live servers, which
// recovery does on its own schedule, take the manager's and the preview's
// locks in one order, so running together they never deadlock.
func TestReleaseEndedAndRecoveryDoNotDeadlock(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	f.runs.ended.Store(true)
	done := make(chan struct{})
	stop := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
				f.manager.liveInstances()
			}
		}
	}()
	released := make(chan error, 1)
	go func() {
		for range 2000 {
			p, err := f.manager.preview("run_1")
			if err != nil {
				released <- err
				return
			}
			if err := f.manager.releaseEnded(t.Context(), p); err != nil {
				released <- err
				return
			}
		}
		released <- nil
	}()
	select {
	case err := <-released:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("releasing ended previews deadlocked with recovery")
	}
	close(stop)
	<-done
}

// A start that waited while the run's preview was let go of starts the
// manager's current preview, not the one it was forgotten as, so no server
// runs where the manager can't reach it.
func TestStartAfterAReleaseStartsTheCurrentPreview(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	stale, err := f.manager.preview("run_1")
	if err != nil {
		t.Fatal(err)
	}
	stale.ops.Lock()
	started := make(chan error, 1)
	go func() {
		_, err := f.manager.Start(t.Context(), "run_1")
		started <- err
	}()
	time.Sleep(100 * time.Millisecond)
	f.manager.mu.Lock()
	delete(f.manager.previews, "run_1")
	f.manager.mu.Unlock()
	stale.ops.Unlock()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
	stale.mu.Lock()
	orphan := stale.server != nil
	stale.mu.Unlock()
	if orphan {
		t.Fatal("the start ran a server on the preview the manager let go of")
	}
}
