package foldergate

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func waits(t *testing.T, take func(context.Context) (func(), error)) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if release, err := take(ctx); !errors.Is(err, context.DeadlineExceeded) {
		if release != nil {
			release()
		}
		t.Fatalf("took the gate, want a wait: %v", err)
	}
}

func TestCommandsShareAFolderAndSetupHoldsItAlone(t *testing.T) {
	gates := New()
	run, otherRun := t.TempDir(), t.TempDir()
	first, err := gates.Share(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	second, err := gates.Share(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	other, err := gates.Hold(t.Context(), otherRun)
	if err != nil {
		t.Fatal("another folder's setup waited")
	}
	other()
	// Setup waits for both commands.
	held := make(chan func())
	go func() {
		release, err := gates.Hold(context.Background(), run)
		if err == nil {
			held <- release
		}
	}()
	time.Sleep(20 * time.Millisecond)
	first()
	select {
	case <-held:
		t.Fatal("setup ran beside a command")
	case <-time.After(20 * time.Millisecond):
	}
	// A waiting setup goes before new commands, so it is never starved.
	waits(t, func(ctx context.Context) (func(), error) { return gates.Share(ctx, run) })
	second()
	release := <-held
	// A command waits while setup runs.
	waits(t, func(ctx context.Context) (func(), error) { return gates.Share(ctx, run) })
	release()
	after, err := gates.Share(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	after()
	gates.mu.Lock()
	defer gates.mu.Unlock()
	if len(gates.folders) != 0 {
		t.Fatalf("idle folders are kept: %v", gates.folders)
	}
}

// A command waiting behind a setup that gives up shares the same gate as a
// setup that comes after, so the two never run together.
func TestAGateIsKeptWhileACommandWaitsOnIt(t *testing.T) {
	gates := New()
	run := t.TempDir()
	command, err := gates.Share(t.Context(), run)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	setup := make(chan error)
	go func() { _, err := gates.Hold(ctx, run); setup <- err }()
	time.Sleep(10 * time.Millisecond)
	waiting := make(chan func())
	go func() {
		release, err := gates.Share(context.Background(), run)
		if err == nil {
			waiting <- release
		}
	}()
	time.Sleep(10 * time.Millisecond)
	cancel()
	if err := <-setup; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled setup: %v", err)
	}
	second := <-waiting
	command()
	waits(t, func(ctx context.Context) (func(), error) { return gates.Hold(ctx, run) })
	second()
}

// A folder named through a link shares the folder's gate.
func TestAFolderHasOneGateWhateverNamesIt(t *testing.T) {
	gates := New()
	run := t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(run, alias); err != nil {
		t.Fatal(err)
	}
	command, err := gates.Share(t.Context(), alias)
	if err != nil {
		t.Fatal(err)
	}
	defer command()
	waits(t, func(ctx context.Context) (func(), error) { return gates.Hold(ctx, run) })
}
