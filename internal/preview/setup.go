package preview

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"kingdom/internal/processguardian"
)

// maxSetupInputBytes bounds each input a fingerprint reads.
const maxSetupInputBytes = 64 << 20

// install is a running setup, after which the preview's server starts.
type install struct {
	cancel context.CancelFunc
	// done closes once the install, and the server start that may follow
	// it, are over.
	done chan struct{}

	mu sync.Mutex
	// stopping holds the state a requested stop leaves.
	stopping   State
	stopReason string
	// recordID is the running install's record, which recovery leaves alone.
	recordID string
}

func (i *install) stopAs(state State, reason string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.stopping == "" {
		i.stopping, i.stopReason = state, reason
	}
	i.cancel()
}

// beginInstall runs the preview's setup in the background, then starts its
// server. The caller holds p.ops and nothing runs.
func (m *Manager) beginInstall(p *preview, plan launchPlan, fingerprint string, out *output) {
	ctx, cancel := context.WithCancel(context.Background())
	running := &install{cancel: cancel, done: make(chan struct{})}
	p.mu.Lock()
	p.install, p.out = running, out
	p.state, p.reason = StateInstalling, ""
	p.stopAtRunEnd = !plan.ended
	status := p.statusLocked()
	p.mu.Unlock()
	p.publish(Event{Status: &status})
	go func() {
		defer cancel()
		err := m.runSetup(ctx, p, plan, out)
		if err == nil {
			err = m.recordFingerprint(p.runID, fingerprint)
		}
		if err == nil {
			launchCtx, launchCancel := context.WithTimeout(ctx, launchTimeout)
			err = m.launchServer(launchCtx, p, plan, out)
			launchCancel()
		}
		running.mu.Lock()
		state, reason := running.stopping, running.stopReason
		running.mu.Unlock()
		p.mu.Lock()
		p.install = nil
		if err != nil {
			if state == "" {
				state, reason = StateCrashed, err.Error()
			}
			p.state, p.reason = state, reason
			p.stopIdleLocked()
			out.close()
		}
		status := p.statusLocked()
		p.mu.Unlock()
		close(running.done)
		p.publish(Event{Status: &status})
	}()
}

// runSetup runs the declared setup as a guarded command alone in the run's
// folder: it waits for the agent commands running there, and new ones wait
// for it. It writes only generated folders and reaches only the network of
// the run's building node.
func (m *Manager) runSetup(ctx context.Context, p *preview, plan launchPlan, out *output) error {
	setup := plan.declaration.Setup
	ctx, cancel := context.WithTimeout(ctx, setup.Timeout)
	defer cancel()
	say := func(text string) { out.add(text); p.line(text) }
	say("Waiting for the run's commands to finish before installing")
	release, err := m.cfg.Sandboxes.HoldFolder(ctx, plan.folder)
	if err != nil {
		return setupError(ctx, err, setup.Timeout)
	}
	defer release()
	if err := createInstallFolders(plan.folder, setup.Inputs); err != nil {
		return err
	}
	say("Installing: " + setup.Command)
	handle, record, done, err := m.startGuarded(ctx, p.runID, func(scratch, home string) (processguardian.Command, func(processguardian.Result), error) {
		spec, done, err := m.cfg.Sandboxes.SetupSandbox(ctx, p.runID, plan.folder, plan.directory, scratch, home)
		if err != nil {
			return processguardian.Command{}, nil, &StartError{err}
		}
		command, err := serverCommand(setup.Command, plan.directory, spec)
		return command, done, err
	})
	if err != nil {
		return setupError(ctx, err, setup.Timeout)
	}
	p.mu.Lock()
	if p.install != nil {
		p.install.recordID = record.id
	}
	p.mu.Unlock()
	m.endLaunch(record.id)
	stopped := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			stopCtx, stopCancel := context.WithTimeout(context.Background(), time.Minute)
			defer stopCancel()
			_ = handle.Cancel(stopCtx)
		case <-stopped:
		}
	}()
	var streams sync.WaitGroup
	streams.Add(2)
	go func() { defer streams.Done(); out.copy(handle.Stdout(), p.line) }()
	go func() { defer streams.Done(); out.copy(handle.Stderr(), p.line) }()
	result, waitErr := handle.Wait(context.Background())
	close(stopped)
	streams.Wait()
	done(result)
	m.closeIfProven(record, result)
	switch {
	case waitErr != nil:
		return fmt.Errorf("the install's guardian failed: %w", waitErr)
	case ctx.Err() != nil:
		return setupError(ctx, ctx.Err(), setup.Timeout)
	case result.ExitCode != 0 || result.ExitSignal != 0 || result.Forced:
		return fmt.Errorf("the install %s", strings.TrimPrefix(crashReason(result, nil, ""), "the server "))
	}
	return nil
}

func setupError(ctx context.Context, err error, timeout time.Duration) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return fmt.Errorf("the install did not finish within %s", timeout)
	}
	return err
}

// installFolders are the folders a setup input's ecosystem installs into,
// next to the input. Linux and Windows make only existing folders writable,
// so these are created before the install; nothing else is.
var installFolders = map[string]string{
	"package-lock.json": "node_modules", "npm-shrinkwrap.json": "node_modules", "pnpm-lock.yaml": "node_modules",
	"yarn.lock": "node_modules", "bun.lock": "node_modules", "bun.lockb": "node_modules",
	"uv.lock": ".venv", "poetry.lock": ".venv", "pdm.lock": ".venv", "Pipfile.lock": ".venv",
}

// createInstallFolders creates the install folder each input implies,
// through the run's folder without following links out of it.
func createInstallFolders(folder string, inputs []string) error {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return fmt.Errorf("open the run's folder: %w", err)
	}
	defer root.Close()
	for _, input := range inputs {
		name, ok := installFolders[filepath.Base(input)]
		if !ok {
			continue
		}
		path := filepath.Join(filepath.Dir(input), name)
		if _, err := root.Lstat(path); err == nil {
			continue
		}
		if err := root.Mkdir(path, 0o755); err != nil && !errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("create %s for the install: %w", path, err)
		}
	}
	return nil
}

// setupFingerprint is a digest of the run's folder's identity, the setup's
// command and its inputs' contents, read through the folder without
// following links out of it. A missing input counts as missing. A folder
// created again, which has lost its installed packages, installs again.
func setupFingerprint(folder string, setup Setup) (string, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return "", fmt.Errorf("open the run's folder: %w", err)
	}
	defer root.Close()
	identity, err := folderIdentity(folder)
	if err != nil {
		return "", fmt.Errorf("identify the run's folder: %w", err)
	}
	digest := sha256.New()
	fmt.Fprintf(digest, "folder\x00%s\x00command\x00%s\x00", identity, setup.Command)
	for _, input := range setup.Inputs {
		fmt.Fprintf(digest, "input\x00%s\x00", filepath.ToSlash(input))
		file, err := openRegular(root, input)
		if errors.Is(err, fs.ErrNotExist) {
			digest.Write([]byte("missing\x00"))
			continue
		}
		if err != nil {
			return "", fmt.Errorf("read setup input %s: %w", input, err)
		}
		info, err := file.Stat()
		if err == nil && info.Size() > maxSetupInputBytes {
			err = fmt.Errorf("it is larger than %d MiB", maxSetupInputBytes>>20)
		}
		if err == nil {
			fmt.Fprintf(digest, "%d\x00", info.Size())
			_, err = io.Copy(digest, io.LimitReader(file, maxSetupInputBytes))
		}
		_ = file.Close()
		if err != nil {
			return "", fmt.Errorf("read setup input %s: %w", input, err)
		}
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func (m *Manager) fingerprintPath(runID string) string {
	return filepath.Join(m.logFolder(runID), "setup.sha256")
}

// installedFingerprint is the fingerprint of the run's last setup that
// succeeded, or empty.
func (m *Manager) installedFingerprint(runID string) string {
	raw, err := os.ReadFile(m.fingerprintPath(runID))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (m *Manager) recordFingerprint(runID, fingerprint string) error {
	if err := os.WriteFile(m.fingerprintPath(runID), []byte(fingerprint+"\n"), 0o600); err != nil {
		return fmt.Errorf("record the setup: %w", err)
	}
	return nil
}
