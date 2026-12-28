package preview

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"kingdom/internal/processguardian"
)

// State is where a run's preview is in its life.
type State string

const (
	// StateStopped means no server runs: never started, or stopped on
	// request or because its run ended.
	StateStopped State = "stopped"
	// StateInstalling means the setup installs the server's dependencies.
	StateInstalling State = "installing"
	// StateStarting means the server runs and has not answered yet.
	StateStarting State = "starting"
	// StateReady means the server answers at the preview's URL.
	StateReady State = "ready"
	// StateCrashed means the server ended on its own, or never answered in
	// time and was stopped. Its output stays.
	StateCrashed State = "crashed"
	// StatePaused means the server was stopped because no one viewed it.
	// The next start serves it on the same port again.
	StatePaused State = "paused"
)

// Status is what a run's preview shows.
type Status struct {
	State State
	// URL is the preview's front on localhost, set from its first start
	// until it lets go of its port. It stays the same across restarts,
	// reinstalls and an active run's pauses, and a page opened there wakes
	// a paused server.
	URL string
	// Reason says why the server stopped or crashed.
	Reason string
	// Output is the server's latest lines, oldest first.
	Output []string
}

// Event is a change a viewer sees: a new status or one line of output.
type Event struct {
	Status *Status
	Line   string
}

// Runner starts guarded commands, as *processguardian.Runner does.
type Runner interface {
	Start(ctx context.Context, command processguardian.Command, persist processguardian.PersistOwnership) (processguardian.Handle, error)
}

// Sandboxes give a server the sandbox an agent's shell has in workspace,
// running in directory: its toolchains and protected paths, without network
// access.
type Sandboxes interface {
	ServerSandbox(ctx context.Context, workspace, directory, scratch, home string) (processguardian.SandboxSpec, error)
	// SetupSandbox is the same with the network of the run's building node,
	// for its setup; done ends its network once the setup's result is known.
	SetupSandbox(ctx context.Context, runID, workspace, directory, scratch, home string) (processguardian.SandboxSpec, func(processguardian.Result), error)
	// HoldFolder keeps agent commands out of folder until release, once the
	// running ones end.
	HoldFolder(ctx context.Context, folder string) (func(), error)
}

// Runs tells the manager about the runs whose previews it serves.
type Runs interface {
	// Folder is the run's folder, or ErrNoFolder once it is gone.
	Folder(ctx context.Context, runID string) (string, error)
	// Ended reports whether the run succeeded, failed or was cancelled.
	Ended(ctx context.Context, runID string) (bool, error)
}

// ErrNoFolder means the run's folder no longer exists, so it has no preview.
var ErrNoFolder = errors.New("the run's folder no longer exists")

// StartError is something in the run's folder that keeps its preview from
// starting, such as a missing or invalid kingdom.yaml. The project can fix
// it; Kingdom cannot.
type StartError struct{ Err error }

func (e *StartError) Error() string { return e.Err.Error() }
func (e *StartError) Unwrap() error { return e.Err }

// Config is what a Manager needs.
type Config struct {
	DB        *sql.DB
	Runner    Runner
	Sandboxes Sandboxes
	Runs      Runs
	// StateRoot holds each server's private home and scratch. It must lie
	// outside every path the sandbox protects.
	StateRoot string
	// LogRoot holds each run's preview log, out of the sandbox's reach.
	LogRoot string
	// GuardianRuntimeRoot is where Runner's guardians publish stop evidence.
	GuardianRuntimeRoot string
	// IdleTimeout is how long a preview runs with no viewer and no request
	// before it pauses.
	IdleTimeout time.Duration
	// UIOrigin is Kingdom's UI, such as http://127.0.0.1:47100: the only
	// page the preview's bridge reports to.
	UIOrigin string
	Now      func() time.Time
	NewID    func() string
}

// Manager runs at most one preview server per run.
type Manager struct {
	cfg Config

	mu       sync.Mutex
	previews map[string]*preview
	// launching are the instances being started, whose folders recovery
	// must leave alone before they are recorded.
	launching map[string]bool
	closed    bool
}

// NewManager makes a manager. Nothing runs until a preview is started.
func NewManager(cfg Config) (*Manager, error) {
	if cfg.DB == nil || cfg.Runner == nil || cfg.Sandboxes == nil || cfg.Runs == nil || cfg.Now == nil || cfg.NewID == nil {
		return nil, fmt.Errorf("preview manager needs its database, runner, sandboxes, runs, clock and ids")
	}
	if strings.TrimSpace(cfg.StateRoot) == "" || strings.TrimSpace(cfg.LogRoot) == "" || strings.TrimSpace(cfg.GuardianRuntimeRoot) == "" || cfg.IdleTimeout <= 0 {
		return nil, fmt.Errorf("preview manager needs its folders and idle timeout")
	}
	if !loopbackOrigin(cfg.UIOrigin) {
		return nil, fmt.Errorf("preview manager needs Kingdom's UI origin on a loopback address, not %q", cfg.UIOrigin)
	}
	return &Manager{cfg: cfg, previews: map[string]*preview{}, launching: map[string]bool{}}, nil
}

// loopbackOrigin reports whether origin is exactly an http origin on a
// loopback IP address, as Kingdom's UI is served.
func loopbackOrigin(origin string) bool {
	parsed, err := url.Parse(origin)
	if err != nil || parsed.Scheme != "http" || parsed.Port() == "" || origin != "http://"+parsed.Host {
		return false
	}
	ip := net.ParseIP(parsed.Hostname())
	return ip != nil && ip.IsLoopback()
}

// preview is one run's preview: its port, kept across restarts and pauses,
// its current server and its viewers.
type preview struct {
	runID string
	// ops lets one start, stop or restart change the preview at a time.
	ops sync.Mutex

	mu      sync.Mutex
	state   State
	reason  string
	port    int
	socket  *os.File
	front   *front
	server  *server
	install *install
	out     *output
	viewers map[chan Event]struct{}
	idle    *idleTimer
	// changed closes at each new status, for requests waiting on the front.
	changed chan struct{}
	// stopAtRunEnd is set for a server started while its run was active.
	stopAtRunEnd bool
	// closed is set once Kingdom stops, so no viewer subscribes after.
	closed bool
}

func newPreview(runID string) *preview {
	return &preview{runID: runID, state: StateStopped, viewers: map[chan Event]struct{}{}, changed: make(chan struct{})}
}

func (m *Manager) preview(runID string) (*preview, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return nil, fmt.Errorf("Kingdom is shutting down")
	}
	p := m.previews[runID]
	if p == nil {
		p = newPreview(runID)
		m.previews[runID] = p
	}
	return p, nil
}

// operate takes the run's preview for one start, stop or restart, its ops
// lock held: the preview the manager holds once that lock is taken. One
// that was let go of meanwhile, as an ended run's is, is never changed, so
// no server runs where the manager cannot reach it.
func (m *Manager) operate(runID string) (*preview, error) {
	for {
		p, err := m.preview(runID)
		if err != nil {
			return nil, err
		}
		p.ops.Lock()
		m.mu.Lock()
		current := m.previews[runID] == p
		m.mu.Unlock()
		if current {
			return p, nil
		}
		p.ops.Unlock()
	}
}

// Status is the run's preview as it is now.
func (m *Manager) Status(runID string) Status {
	m.mu.Lock()
	p := m.previews[runID]
	m.mu.Unlock()
	if p == nil {
		return Status{State: StateStopped}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.statusLocked()
}

// Origin is the address of the run's preview front, such as
// http://localhost:51182, or empty while it has none.
func (m *Manager) Origin(runID string) string {
	m.mu.Lock()
	p := m.previews[runID]
	m.mu.Unlock()
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.front == nil {
		return ""
	}
	return p.front.origin
}

func (p *preview) statusLocked() Status {
	status := Status{State: p.state, Reason: p.reason, Output: []string{}}
	if p.front != nil {
		status.URL = p.front.origin + "/"
	}
	if p.out != nil {
		status.Output = p.out.lines()
	}
	return status
}

// Start starts the run's preview unless it runs, and returns once its server
// is released; readiness follows as events. The run's kingdom.yaml is read
// again each time. A run that ended may be previewed while its folder
// exists.
func (m *Manager) Start(ctx context.Context, runID string) (Status, error) {
	p, err := m.operate(runID)
	if err != nil {
		return Status{}, err
	}
	defer p.ops.Unlock()
	if running := p.running(); running {
		return m.Status(runID), nil
	}
	if err := m.launch(ctx, p, false); err != nil {
		return Status{}, err
	}
	return m.Status(runID), nil
}

// Reinstall stops the run's preview, runs its setup again whatever changed,
// and starts it.
func (m *Manager) Reinstall(ctx context.Context, runID string) (Status, error) {
	p, err := m.operate(runID)
	if err != nil {
		return Status{}, err
	}
	defer p.ops.Unlock()
	if err := m.stop(ctx, p, StateStopped, ""); err != nil {
		return Status{}, err
	}
	if err := m.launch(ctx, p, true); err != nil {
		return Status{}, err
	}
	return m.Status(runID), nil
}

// Stop stops the run's preview and returns once its server is proven
// stopped or ctx ends.
func (m *Manager) Stop(ctx context.Context, runID string) (Status, error) {
	p, err := m.operate(runID)
	if err != nil {
		return Status{}, err
	}
	defer p.ops.Unlock()
	if err := m.stop(ctx, p, StateStopped, ""); err != nil {
		return Status{}, err
	}
	return m.Status(runID), nil
}

// Restart stops the run's preview and starts it again on the same port.
func (m *Manager) Restart(ctx context.Context, runID string) (Status, error) {
	p, err := m.operate(runID)
	if err != nil {
		return Status{}, err
	}
	defer p.ops.Unlock()
	if err := m.stop(ctx, p, StateStopped, ""); err != nil {
		return Status{}, err
	}
	if err := m.launch(ctx, p, false); err != nil {
		return Status{}, err
	}
	return m.Status(runID), nil
}

func (p *preview) running() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.server != nil || p.install != nil
}

// stop ends a running install, if any, and asks the running server to stop
// and waits for its proven end. The caller holds p.ops.
func (m *Manager) stop(ctx context.Context, p *preview, state State, reason string) error {
	p.mu.Lock()
	if installing := p.install; installing != nil {
		installing.stopAs(state, reason)
		p.mu.Unlock()
		select {
		case <-installing.done:
		case <-ctx.Done():
			return fmt.Errorf("the preview's setup is still stopping: %w", ctx.Err())
		}
		p.mu.Lock()
	}
	running := p.server
	if running == nil {
		// Only a running server pauses; any other stop clears a crash.
		if state != StatePaused {
			p.state, p.reason = state, reason
		}
		p.mu.Unlock()
		return nil
	}
	running.stopAs(state, reason)
	p.mu.Unlock()
	if err := running.handle.Cancel(ctx); err != nil {
		return fmt.Errorf("stop the preview server: %w", err)
	}
	select {
	case <-running.exited:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("the preview server is still stopping: %w", ctx.Err())
	}
}

// Close stops every preview and releases their ports. Servers that do not
// stop within ctx are left to their guardians, which stop them once Kingdom
// is gone, and to recovery at the next start.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	previews := make([]*preview, 0, len(m.previews))
	for _, p := range m.previews {
		previews = append(previews, p)
	}
	m.mu.Unlock()
	var stopErr error
	for _, p := range previews {
		p.ops.Lock()
		stopErr = errors.Join(stopErr, m.stop(ctx, p, StateStopped, "Kingdom stopped"))
		p.mu.Lock()
		p.closed = true
		p.releasePortLocked()
		for viewer := range p.viewers {
			delete(p.viewers, viewer)
			close(viewer)
		}
		p.mu.Unlock()
		p.ops.Unlock()
	}
	return stopErr
}

func (p *preview) releasePortLocked() {
	if p.socket != nil {
		_ = p.socket.Close()
	}
	if p.front != nil {
		p.front.close()
	}
	p.socket, p.port, p.front = nil, 0, nil
}
