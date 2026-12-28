package agentbrowser

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"kingdom/internal/browserinstall"
)

// InstallState is where the browser's install is.
type InstallState string

const (
	// InstallPreparing means the browser is being installed.
	InstallPreparing InstallState = "preparing"
	// InstallReady means the browser is installed and its system libraries
	// are there.
	InstallReady InstallState = "ready"
	// InstallFailed means the last install failed; the next use tries
	// again.
	InstallFailed InstallState = "failed"
	// InstallNotStarted means nothing has asked for the browser yet.
	InstallNotStarted InstallState = "not_started"
)

// installFunc installs the browser and returns its executable, and a release
// that lets a later install remove the version.
type installFunc func(ctx context.Context) (executable string, release func(), err error)

// Installation installs the pinned browser at most once at a time, starting
// when Kingdom starts so the first agent that opens a page rarely waits, and
// hands its executable to every browser. A failed install is kept for people
// to see and tried again at the next use.
type Installation struct {
	install installFunc
	ctx     context.Context
	cancel  context.CancelFunc

	mu         sync.Mutex
	attempt    *installAttempt
	executable string
	release    func()
	failure    error
	closed     bool
}

type installAttempt struct{ done chan struct{} }

// NewInstallation installs into root, the browser folder every project on
// this computer shares.
func NewInstallation(root string) *Installation {
	return newInstallation(func(ctx context.Context) (string, func(), error) {
		installation, err := browserinstall.Install(ctx, root)
		if err != nil {
			return "", nil, err
		}
		if err := browserinstall.CheckLibraries(ctx, installation.Executable); err != nil {
			_ = installation.Close()
			return "", nil, err
		}
		return installation.Executable, func() { _ = installation.Close() }, nil
	})
}

func newInstallation(install installFunc) *Installation {
	ctx, cancel := context.WithCancel(context.Background())
	return &Installation{install: install, ctx: ctx, cancel: cancel}
}

// Start begins the install in the background unless it is installed or
// installing.
func (i *Installation) Start() {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.beginLocked()
}

func (i *Installation) beginLocked() *installAttempt {
	if i.closed || i.executable != "" {
		return nil
	}
	if i.attempt != nil {
		return i.attempt
	}
	attempt := &installAttempt{done: make(chan struct{})}
	i.attempt = attempt
	go func() {
		defer close(attempt.done)
		started := time.Now()
		executable, release, err := i.install(i.ctx)
		i.mu.Lock()
		defer i.mu.Unlock()
		i.attempt = nil
		if err != nil {
			i.failure = err
			if !errors.Is(err, context.Canceled) {
				slog.Warn("the browser for agents is not installed", "error", err)
			}
			return
		}
		if i.closed {
			release()
			return
		}
		i.executable, i.release, i.failure = executable, release, nil
		slog.Info("the browser for agents is installed", "duration", time.Since(started).Round(time.Millisecond))
	}()
	return attempt
}

// Executable returns the installed browser, installing it first if needed.
func (i *Installation) Executable(ctx context.Context) (string, error) {
	i.mu.Lock()
	if i.executable != "" {
		defer i.mu.Unlock()
		return i.executable, nil
	}
	if i.closed {
		i.mu.Unlock()
		return "", errors.New("Kingdom is shutting down")
	}
	attempt := i.beginLocked()
	i.mu.Unlock()
	select {
	case <-attempt.done:
	case <-ctx.Done():
		return "", ctx.Err()
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.executable != "" {
		return i.executable, nil
	}
	return "", installError(i.failure)
}

// State says where the install is, and why it failed.
func (i *Installation) State() (InstallState, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	switch {
	case i.executable != "":
		return InstallReady, nil
	case i.attempt != nil:
		return InstallPreparing, nil
	case i.failure != nil:
		return InstallFailed, installError(i.failure)
	default:
		return InstallNotStarted, nil
	}
}

// Close ends a running install and lets later installs remove the version.
func (i *Installation) Close() {
	i.mu.Lock()
	i.closed = true
	attempt, release := i.attempt, i.release
	i.release = nil
	i.mu.Unlock()
	i.cancel()
	if attempt != nil {
		<-attempt.done
	}
	if release != nil {
		release()
	}
}

// installError says what keeps the browser away, in words for the agent and
// the people watching.
func installError(err error) error {
	if err == nil {
		return errors.New("the browser is not installed")
	}
	if errors.Is(err, browserinstall.ErrUnsupported) {
		return err
	}
	return fmt.Errorf("the browser could not be installed: %w", err)
}
