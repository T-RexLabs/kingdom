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
	open := map[string]bool{}
	unproven := 0
	for _, record := range records {
		if live[record.id] {
			open[record.id] = true
			continue
		}
		basis, evidence, stopped := m.stopped(record)
		if !stopped {
			open[record.id] = true
			unproven++
			continue
		}
		if err := closeInstance(ctx, m.cfg.DB, record.id, basis, m.cfg.Now()); err != nil {
			return unproven, err
		}
		m.removeClosed(record, evidence)
	}
	m.removeUnrecordedFolders(open)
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
// record: left by a crash between a server's end and the removal.
func (m *Manager) removeUnrecordedFolders(open map[string]bool) {
	entries, err := os.ReadDir(m.cfg.StateRoot)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("preview folder cleanup deferred", "error", err)
		}
		return
	}
	live := m.liveInstances()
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
// releases their ports. One sweep covers every way a run ends. A preview
// started on a run that had already ended stays until no one views it.
func (m *Manager) StopEndedRuns(ctx context.Context) error {
	m.mu.Lock()
	var candidates []*preview
	for _, p := range m.previews {
		p.mu.Lock()
		if p.server != nil && p.stopAtRunEnd {
			candidates = append(candidates, p)
		}
		p.mu.Unlock()
	}
	m.mu.Unlock()
	var stopErr error
	for _, p := range candidates {
		ended, err := m.cfg.Runs.Ended(ctx, p.runID)
		if err != nil || !ended {
			stopErr = errors.Join(stopErr, err)
			continue
		}
		stopErr = errors.Join(stopErr, m.stopEnded(ctx, p))
	}
	return stopErr
}

func (m *Manager) stopEnded(ctx context.Context, p *preview) error {
	p.ops.Lock()
	defer p.ops.Unlock()
	// The run may have been reopened, or the preview restarted, meanwhile.
	p.mu.Lock()
	still := p.server != nil && p.stopAtRunEnd
	p.mu.Unlock()
	if !still {
		return nil
	}
	if ended, err := m.cfg.Runs.Ended(ctx, p.runID); err != nil || !ended {
		return err
	}
	stopCtx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	if err := m.stop(stopCtx, p, StateStopped, "the run ended"); err != nil {
		return fmt.Errorf("stop the preview of ended run %s: %w", p.runID, err)
	}
	p.mu.Lock()
	p.releasePortLocked()
	p.mu.Unlock()
	return nil
}
