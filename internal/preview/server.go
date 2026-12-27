package preview

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"sync"
	"time"

	"kingdom/internal/commandsandbox"
	"kingdom/internal/processguardian"
	"kingdom/internal/trackedfs"
)

// server is one run of a preview's dev server.
type server struct {
	handle processguardian.Handle
	record instance
	// exited closes once the server's guardian reported its end.
	exited chan struct{}

	mu sync.Mutex
	// stopping holds the state a requested stop leaves, so the exit is not
	// taken for a crash.
	stopping    State
	stopReason  string
	notAnswered string
	// address is where the server answered its readiness check, set once
	// it is ready; the front connects there. Guarded by the preview's mu.
	address string
}

func (s *server) stopAs(state State, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopping == "" {
		s.stopping, s.stopReason = state, reason
	}
}

// pollingVariables make Node's file watchers poll every 0.3 s on macOS,
// where the sandbox keeps FSEvents out of reach: chokidar's for Vite and
// others, Watchpack's for webpack.
var pollingVariables = map[string]string{"CHOKIDAR_USEPOLLING": "1", "CHOKIDAR_INTERVAL": "300", "WATCHPACK_POLLING": "true"}

// launchTimeout bounds a server's launch, which goes on if the request that
// asked for it ends: an abandoned launch would leave its record to recovery.
const launchTimeout = 30 * time.Second

// launchPlan is what a start found in the run's folder.
type launchPlan struct {
	folder      string
	directory   string
	declaration Declaration
	ended       bool
}

// launch starts the preview from the run's kingdom.yaml: its setup first, in
// the background, when it is due or reinstall asks for it, then its server.
// The caller holds p.ops and nothing runs.
func (m *Manager) launch(ctx context.Context, p *preview, reinstall bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), launchTimeout)
	defer cancel()
	plan, err := m.plan(ctx, p)
	if err != nil {
		return err
	}
	if err := m.ensureFront(p); err != nil {
		return err
	}
	log, err := m.openLog(p.runID)
	if err != nil {
		return err
	}
	out := newOutput(log)
	if setup := plan.declaration.Setup; setup != nil {
		fingerprint, err := setupFingerprint(plan.folder, *setup)
		if err != nil {
			out.close()
			return &StartError{err}
		}
		if reinstall || fingerprint != m.installedFingerprint(p.runID) {
			m.beginInstall(p, plan, fingerprint, out)
			return nil
		}
	}
	if err := m.launchServer(ctx, p, plan, out); err != nil {
		out.close()
		return err
	}
	return nil
}

// ensureFront opens p's front unless it has one. The caller holds p.ops.
func (m *Manager) ensureFront(p *preview) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return fmt.Errorf("Kingdom is shutting down")
	}
	if p.front != nil {
		return nil
	}
	front, err := m.openFront(p)
	if err != nil {
		return err
	}
	p.front = front
	return nil
}

// plan checks the run's folder and its kingdom.yaml.
func (m *Manager) plan(ctx context.Context, p *preview) (launchPlan, error) {
	folder, err := m.cfg.Runs.Folder(ctx, p.runID)
	if errors.Is(err, ErrNoFolder) {
		return launchPlan{}, &StartError{err}
	}
	if err != nil {
		return launchPlan{}, err
	}
	if err := folderAvailable(ctx, m.cfg.DB, p.runID); err != nil {
		return launchPlan{}, startError(err)
	}
	declaration, err := ReadDeclaration(folder)
	if err != nil {
		return launchPlan{}, &StartError{err}
	}
	directory, err := commandDirectory(folder, declaration.Dir)
	if err != nil {
		return launchPlan{}, &StartError{err}
	}
	ended, err := m.cfg.Runs.Ended(ctx, p.runID)
	if err != nil {
		return launchPlan{}, err
	}
	if err := createBuildCaches(folder, declaration.Dir); err != nil {
		return launchPlan{}, &StartError{err}
	}
	return launchPlan{folder: folder, directory: directory, declaration: declaration, ended: ended}, nil
}

// launchServer starts the preview's server, writing to out.
func (m *Manager) launchServer(ctx context.Context, p *preview, plan launchPlan, out *output) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return fmt.Errorf("Kingdom is shutting down")
	}
	if p.socket == nil {
		port, socket, err := commandsandbox.ReserveInboundPort(ctx)
		if err != nil {
			p.mu.Unlock()
			return fmt.Errorf("reserve a port for the preview: %w", err)
		}
		p.port, p.socket = port, socket
	}
	port, socket := p.port, p.socket
	p.mu.Unlock()
	declaration := plan.declaration
	handle, record, _, err := m.startGuarded(ctx, p.runID, func(scratch, home string) (processguardian.Command, func(processguardian.Result), error) {
		spec, err := m.cfg.Sandboxes.ServerSandbox(ctx, plan.folder, plan.directory, scratch, home)
		if err != nil {
			return processguardian.Command{}, nil, &StartError{err}
		}
		spec.InboundPort = &processguardian.InboundPort{Port: port, Socket: socket}
		spec.Variables = serverVariables(declaration, port)
		command, err := serverCommand(declaration.Command, plan.directory, spec)
		return command, nil, err
	})
	if err != nil {
		return startError(fmt.Errorf("start the preview server: %w", err))
	}
	running := &server{handle: handle, record: record, exited: make(chan struct{})}

	p.mu.Lock()
	p.server, p.out = running, out
	p.state, p.reason = StateStarting, ""
	p.stopAtRunEnd = !plan.ended
	p.armIdleLocked(m)
	status := p.statusLocked()
	p.mu.Unlock()
	m.endLaunch(record.id)
	p.publish(Event{Status: &status})

	var streams sync.WaitGroup
	streams.Add(2)
	go func() { defer streams.Done(); out.copy(handle.Stdout(), p.line) }()
	go func() { defer streams.Done(); out.copy(handle.Stderr(), p.line) }()
	go func() {
		result, waitErr := handle.Wait(context.Background())
		streams.Wait()
		m.exited(p, running, result, waitErr)
	}()
	go m.awaitReady(p, running, port, declaration.Ready, declaration.StartTimeout)
	return nil
}

// serverCommand runs command in the shell on the read-only workspace whose
// generated folders take writes.
func serverCommand(command, directory string, spec processguardian.SandboxSpec) (processguardian.Command, error) {
	path, args, err := shellCommand(command)
	if err != nil {
		return processguardian.Command{}, err
	}
	spec.ReadOnlyWorkspace = true
	spec.WritableNames = trackedfs.GeneratedDirectoryNames()
	return processguardian.Command{Path: path, Args: args, Dir: directory, Sandbox: &spec}, nil
}

// startGuarded starts one of a preview's guarded processes, its install or
// its server, with folders of its own that prepare fills into the command.
// It is recorded before its guardian releases it. Its folders go once it is
// proven stopped, never while it may run; done, if prepare returns one, is
// given the process's result when it is known. A started process stays
// among the launching ones, which recovery leaves alone, until the caller
// has published it and calls endLaunch.
func (m *Manager) startGuarded(ctx context.Context, runID string, prepare func(scratch, home string) (processguardian.Command, func(processguardian.Result), error)) (processguardian.Handle, instance, func(processguardian.Result), error) {
	id := m.cfg.NewID()
	if !m.beginLaunch(id) {
		return nil, instance{}, nil, fmt.Errorf("Kingdom is shutting down")
	}
	started := false
	defer func() {
		if !started {
			m.endLaunch(id)
		}
	}()
	stateDir, home, scratch, err := createStateDir(m.cfg.StateRoot, id)
	if err != nil {
		return nil, instance{}, nil, err
	}
	keepFolders := false
	defer func() {
		if !keepFolders {
			_ = os.RemoveAll(stateDir)
		}
	}()
	command, done, err := prepare(scratch, home)
	if err != nil {
		if done != nil {
			done(processguardian.Result{Quiescent: true})
		}
		return nil, instance{}, nil, err
	}
	if done == nil {
		done = func(processguardian.Result) {}
	}
	record := instance{id: id, runID: runID, stateDir: stateDir}
	handle, err := m.cfg.Runner.Start(ctx, command, func(ctx context.Context, ownership processguardian.Ownership) error {
		ownership.QuiescenceCapability = ""
		encoded, err := json.Marshal(ownership)
		if err != nil {
			return err
		}
		record.guardID, record.ownershipJSON = ownership.GuardID, string(encoded)
		return registerInstance(ctx, m.cfg.DB, record, m.cfg.Now())
	})
	if err != nil {
		var failed *processguardian.LaunchError
		result := processguardian.Result{Quiescent: true}
		if errors.As(err, &failed) {
			result = failed.Result
			if result.Quiescent {
				record.guardID = result.GuardID
				m.closeIfProven(record, result)
			} else {
				keepFolders = true
			}
		}
		done(result)
		return nil, instance{}, nil, err
	}
	keepFolders, started = true, true
	_ = handle.Stdin().Close()
	return handle, record, done, nil
}

// startError marks a folder that is being removed or replaced as the run's
// to fix, by waiting; other errors are Kingdom's.
func startError(err error) error {
	if errors.Is(err, errFolderUnavailable) {
		return &StartError{err}
	}
	return err
}

func trimLeadingSlash(path string) string {
	if len(path) > 0 && path[0] == '/' {
		return path[1:]
	}
	return path
}

// commandDirectory is the declared folder inside the run's folder, which
// must be a folder there, links resolved.
func commandDirectory(folder, relative string) (string, error) {
	directory, err := filepath.EvalSymlinks(filepath.Join(folder, relative))
	if err != nil {
		return "", fmt.Errorf("the preview's cwd %q: %w", relative, err)
	}
	root, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return "", err
	}
	inside, err := filepath.Rel(root, directory)
	if err != nil || !filepath.IsLocal(inside) && inside != "." {
		return "", fmt.Errorf("the preview's cwd %q is outside the run's folder", relative)
	}
	if info, err := os.Stat(directory); err != nil || !info.IsDir() {
		return "", fmt.Errorf("the preview's cwd %q is not a folder", relative)
	}
	return directory, nil
}

// serverVariables are PORT, the declared variables, and on macOS the
// polling settings a declaration does not set itself.
func serverVariables(declaration Declaration, port int) []string {
	variables := map[string]string{}
	if runtime.GOOS == "darwin" {
		maps.Copy(variables, pollingVariables)
	}
	maps.Copy(variables, declaration.Env)
	variables["PORT"] = strconv.Itoa(port)
	entries := make([]string, 0, len(variables))
	for _, name := range slices.Sorted(maps.Keys(variables)) {
		entries = append(entries, name+"="+variables[name])
	}
	return entries
}

// awaitReady marks the server ready once it answers at path on port, or
// stops it if it does not within its start timeout.
func (m *Manager) awaitReady(p *preview, running *server, port int, path string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	path = "/" + trimLeadingSlash(path)
	address, err := waitReady(ctx, fmt.Sprintf("http://localhost:%d%s", port, path), running.exited)
	if errors.Is(err, errServerExited) {
		return
	}
	if err != nil {
		running.mu.Lock()
		running.notAnswered = fmt.Sprintf("the server did not answer at %s within %s", path, timeout)
		running.mu.Unlock()
		stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Minute)
		defer stopCancel()
		_ = running.handle.Cancel(stopCtx)
		return
	}
	p.mu.Lock()
	if p.server != running || p.state != StateStarting {
		p.mu.Unlock()
		return
	}
	p.state = StateReady
	running.address = address
	status := p.statusLocked()
	p.mu.Unlock()
	p.publish(Event{Status: &status})
}

// exited records how the server ended and what the preview shows now.
func (m *Manager) exited(p *preview, running *server, result processguardian.Result, waitErr error) {
	defer close(running.exited)
	m.closeIfProven(running.record, result)
	running.mu.Lock()
	state, reason := running.stopping, running.stopReason
	if state == "" {
		state, reason = StateCrashed, crashReason(result, waitErr, running.notAnswered)
	}
	running.mu.Unlock()
	p.mu.Lock()
	if p.server == running {
		p.server = nil
		p.state, p.reason = state, reason
		p.stopIdleLocked()
		if p.front != nil {
			p.front.transport.CloseIdleConnections()
		}
	}
	if p.out != nil {
		p.out.close()
	}
	status := p.statusLocked()
	p.mu.Unlock()
	p.publish(Event{Status: &status})
}

func crashReason(result processguardian.Result, waitErr error, notAnswered string) string {
	switch {
	case notAnswered != "":
		return notAnswered
	case waitErr != nil:
		return fmt.Sprintf("the server's guardian failed: %v", waitErr)
	case result.FailureCode == processguardian.FailureDescendantLeak:
		return fmt.Sprintf("the server exited with status %d and left processes running, which were stopped", result.ExitCode)
	case result.FailureText != "" && result.FailureCode != processguardian.FailureCancelled:
		return result.FailureText
	case result.ExitSignal != 0:
		return fmt.Sprintf("the server ended on signal %d", result.ExitSignal)
	default:
		return fmt.Sprintf("the server exited with status %d", result.ExitCode)
	}
}

// closeIfProven closes the server's record with its guardian's evidence and
// removes its folders. Without that proof the record stays open for
// recovery, which accepts the process's proven absence too.
func (m *Manager) closeIfProven(record instance, result processguardian.Result) {
	if !result.Quiescent || result.EvidenceJSON == "" || record.guardID == "" {
		return
	}
	// A record that was never written is closed already.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := closeInstance(ctx, m.cfg.DB, record.id, closedByGuardian, m.cfg.Now()); err != nil {
		slog.Warn("preview server closure deferred to recovery", "instance_id", record.id, "error", err)
		return
	}
	m.removeClosed(record, result.EvidenceJSON)
}

// removeClosed removes a closed server's evidence, as the guardian wrote it,
// and folders.
func (m *Manager) removeClosed(record instance, evidence string) {
	if evidence != "" {
		if err := processguardian.RemoveQuiescenceEvidence(m.cfg.GuardianRuntimeRoot, record.guardID, evidence); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("preview server stop evidence cleanup deferred", "instance_id", record.id, "error", err)
		}
	}
	if err := os.RemoveAll(record.stateDir); err != nil {
		slog.Warn("preview server folder cleanup deferred", "instance_id", record.id, "error", err)
	}
}

// openLog opens the run's preview log for this server, replacing the last
// server's: the log holds what the preview shows, in full.
func (m *Manager) openLog(runID string) (*os.File, error) {
	folder := m.logFolder(runID)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return nil, fmt.Errorf("create the preview log folder: %w", err)
	}
	log, err := os.OpenFile(filepath.Join(folder, "preview.log"), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open the preview log: %w", err)
	}
	_, _ = fmt.Fprintf(log, "--- preview of run %s started at %s\n", runID, m.cfg.Now().UTC().Format(time.RFC3339))
	return log, nil
}

func (m *Manager) logFolder(runID string) string {
	return filepath.Join(m.cfg.LogRoot, fmt.Sprintf("%x", sha256.Sum256([]byte(runID))))
}

func (m *Manager) beginLaunch(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return false
	}
	m.launching[id] = true
	return true
}

func (m *Manager) endLaunch(id string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.launching, id)
}
