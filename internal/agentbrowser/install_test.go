package agentbrowser

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"
)

// The install started at Kingdom's start serves every browser after it, and
// one that is still running is waited for.
func TestInstallationIsWaitedForAndShared(t *testing.T) {
	release := make(chan struct{})
	var installs atomic.Int32
	installation := newInstallation(func(ctx context.Context) (string, func(), error) {
		installs.Add(1)
		select {
		case <-release:
		case <-ctx.Done():
			return "", nil, ctx.Err()
		}
		return "/browser/chrome", func() {}, nil
	})
	t.Cleanup(installation.Close)
	installation.Start()
	if state, _ := installation.State(); state != InstallPreparing {
		t.Fatalf("state while installing: %s", state)
	}
	waiting := make(chan string)
	go func() {
		executable, _ := installation.Executable(t.Context())
		waiting <- executable
	}()
	select {
	case <-waiting:
		t.Fatal("the executable came before the install ended")
	case <-time.After(50 * time.Millisecond):
	}
	close(release)
	if executable := <-waiting; executable != "/browser/chrome" {
		t.Fatalf("executable %q", executable)
	}
	if executable, err := installation.Executable(t.Context()); err != nil || executable != "/browser/chrome" || installs.Load() != 1 {
		t.Fatalf("second use: %q, %v, %d installs", executable, err, installs.Load())
	}
	if state, err := installation.State(); state != InstallReady || err != nil {
		t.Fatalf("state after the install: %s, %v", state, err)
	}
}

// A failed install is kept for people to see, and the next use tries again,
// so a network that was down at Kingdom's start does not keep the browser
// away.
func TestFailedInstallIsTriedAgainAtTheNextUse(t *testing.T) {
	offline := errors.New("offline")
	var installs atomic.Int32
	installation := newInstallation(func(context.Context) (string, func(), error) {
		if installs.Add(1) == 1 {
			return "", nil, offline
		}
		return "/browser/chrome", func() {}, nil
	})
	t.Cleanup(installation.Close)
	if _, err := installation.Executable(t.Context()); !errors.Is(err, offline) {
		t.Fatalf("first use: %v", err)
	}
	if state, err := installation.State(); state != InstallFailed || !errors.Is(err, offline) {
		t.Fatalf("state after a failed install: %s, %v", state, err)
	}
	if executable, err := installation.Executable(t.Context()); err != nil || executable != "/browser/chrome" {
		t.Fatalf("second use: %q, %v", executable, err)
	}
}

// Close ends an install that is running and releases the installed version.
func TestInstallationCloseEndsTheInstallAndReleasesTheBrowser(t *testing.T) {
	var released atomic.Bool
	started := make(chan struct{})
	installation := newInstallation(func(ctx context.Context) (string, func(), error) {
		close(started)
		<-ctx.Done()
		return "", nil, ctx.Err()
	})
	installation.Start()
	<-started
	installation.Close()
	if _, err := installation.Executable(t.Context()); err == nil {
		t.Fatal("a closed installation gave an executable")
	}

	done := newInstallation(func(context.Context) (string, func(), error) {
		return "/browser/chrome", func() { released.Store(true) }, nil
	})
	if _, err := done.Executable(t.Context()); err != nil {
		t.Fatal(err)
	}
	done.Close()
	if !released.Load() {
		t.Fatal("Close kept the installed browser in use")
	}
}
