package preview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"kingdom/internal/processguardian"
)

// Recover closes the records of preview servers that are proven stopped but
// were never closed, such as after a Kingdom crash, and removes their
// folders and the folders no open record names. It returns how many records
// stay open without proof, to be checked again on the next pass.
func (m *Manager) Recover(ctx context.Context) (int, error) {
	records, err := openInstances(ctx, m.cfg.DB)
	if err != nil {
		return 0, err
	}
	live := m.liveInstances()
	unproven := 0
	for _, record := range records {
		if live[record.id] {
			continue
		}
		basis, evidence, stopped := m.stopped(record)
		if !stopped {
			unproven++
			continue
		}
		if err := closeInstance(ctx, m.cfg.DB, record.id, basis, m.cfg.Now()); err != nil {
			return unproven, err
		}
		m.removeClosed(record, evidence)
	}
	m.removeUnrecordedFolders(ctx)
	return unproven, nil
}

// liveInstances are the servers this manager runs or is starting.
func (m *Manager) liveInstances() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := map[string]bool{}
	for id := range m.launching {
		live[id] = true
	}
	for _, p := range m.previews {
		p.mu.Lock()
		if p.server != nil {
			live[p.server.record.id] = true
		}
		if p.install != nil && p.install.recordID != "" {
			live[p.install.recordID] = true
		}
		p.mu.Unlock()
	}
	return live
}

// stopped accepts the guardian's own evidence first, and the proven absence
// of the exact process otherwise.
func (m *Manager) stopped(record instance) (closure, string, bool) {
	if result, _, evidence, err := processguardian.ReadQuiescenceEvidence(m.cfg.GuardianRuntimeRoot, record.guardID); err == nil && result.Quiescent {
		return closedByGuardian, evidence, true
	}
	var ownership processguardian.Ownership
	if err := json.Unmarshal([]byte(record.ownershipJSON), &ownership); err != nil {
		return "", "", false
	}
	if processguardian.ManagedProcessAbsent(ownership.ChildPID, ownership.TreeID, ownership.ChildIdentityToken, ownership.TreeIdentityToken) {
		return closedByAbsence, "", true
	}
	return "", "", false
}

// removeUnrecordedFolders removes server folders that belong to no open
// record and no server starting now: left by a crash between a server's end
// and the removal. The records are read after the servers, so a server that
// ends meanwhile keeps its folder.
func (m *Manager) removeUnrecordedFolders(ctx context.Context) {
	entries, err := os.ReadDir(m.cfg.StateRoot)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("preview folder cleanup deferred", "error", err)
		}
		return
	}
	live := m.liveInstances()
	open, err := openInstanceIDs(ctx, m.cfg.DB)
	if err != nil {
		slog.Warn("preview folder cleanup deferred", "error", err)
		return
	}
	for _, entry := range entries {
		if open[entry.Name()] || live[entry.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(m.cfg.StateRoot, entry.Name())); err != nil {
			slog.Warn("preview folder cleanup deferred", "folder", entry.Name(), "error", err)
		}
	}
}

// StopEndedRuns stops the previews whose runs ended since they started, and
// lets go of every unviewed preview of an ended run that no longer runs:
// its port, its log and, unless it crashed, its entry. One sweep covers every
// way a run ends. A preview started on a run that had already ended runs
// until no one views it.
func (m *Manager) StopEndedRuns(ctx context.Context) error {
	m.mu.Lock()
	previews := make([]*preview, 0, len(m.previews))
	for _, p := range m.previews {
		previews = append(previews, p)
	}
	m.mu.Unlock()
	var sweepErr error
	for _, p := range previews {
		p.mu.Lock()
		busy := p.server != nil || p.install != nil
		// A crashed preview already let go of has nothing left to release.
		letGo := p.state == StateCrashed && p.front == nil
		due := busy && p.stopAtRunEnd || !busy && len(p.viewers) == 0 && !letGo
		p.mu.Unlock()
		if !due {
			continue
		}
		ended, err := m.cfg.Runs.Ended(ctx, p.runID)
		if err != nil || !ended {
			sweepErr = errors.Join(sweepErr, err)
			continue
		}
		sweepErr = errors.Join(sweepErr, m.releaseEnded(ctx, p))
	}
	return sweepErr
}

// releaseEnded stops the preview of an ended run if it runs since before the
// end, and lets go of its port once nothing runs. Once no one views it either,
// its log goes and the preview is forgotten, unless it crashed: then its
// reason and output are all anyone can still learn, so they stay in memory
// until it starts again.
func (m *Manager) releaseEnded(ctx context.Context, p *preview) error {
	p.ops.Lock()
	defer p.ops.Unlock()
	// The run may have been reopened, or the preview restarted, meanwhile.
	if ended, err := m.cfg.Runs.Ended(ctx, p.runID); err != nil || !ended {
		return err
	}
	p.mu.Lock()
	stop := (p.server != nil || p.install != nil) && p.stopAtRunEnd
	p.mu.Unlock()
	if stop {
		stopCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := m.stop(stopCtx, p, StateStopped, "the run ended"); err != nil {
			return fmt.Errorf("stop the preview of ended run %s: %w", p.runID, err)
		}
	}
	// The manager's lock comes first, as everywhere both are held.
	m.mu.Lock()
	p.mu.Lock()
	idle := p.server == nil && p.install == nil
	if idle {
		p.releasePortLocked()
	}
	unviewed := idle && len(p.viewers) == 0
	if unviewed && p.state != StateCrashed && m.previews[p.runID] == p {
		delete(m.previews, p.runID)
	}
	p.mu.Unlock()
	m.mu.Unlock()
	if !unviewed {
		return nil
	}
	if err := os.RemoveAll(m.logFolder(p.runID)); err != nil {
		slog.Warn("preview log cleanup deferred", "run_id", p.runID, "error", err)
	}
	return nil
}
