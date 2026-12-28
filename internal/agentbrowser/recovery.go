package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"kingdom/internal/processguardian"
)

// Recover closes the records of browsers that are proven stopped but were
// never closed, such as after a Kingdom crash, and removes their folders and
// the folders no open record names. It returns how many records stay open
// without proof, to be checked again on the next pass.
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

// liveInstances are the browsers this manager runs or is starting.
func (m *Manager) liveInstances() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	live := map[string]bool{}
	for id := range m.launching {
		live[id] = true
	}
	for _, b := range m.browsers {
		b.mu.Lock()
		if b.session != nil {
			live[b.session.record.id] = true
		}
		b.mu.Unlock()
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

// removeUnrecordedFolders removes browser folders that belong to no open
// record and no browser starting now: left by a crash between a browser's
// end and the removal. The records are read after the browsers, so a browser
// that ends meanwhile keeps its folder.
func (m *Manager) removeUnrecordedFolders(ctx context.Context) {
	entries, err := os.ReadDir(m.cfg.StateRoot)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.Warn("browser folder cleanup deferred", "error", err)
		}
		return
	}
	live := m.liveInstances()
	records, err := openInstances(ctx, m.cfg.DB)
	if err != nil {
		slog.Warn("browser folder cleanup deferred", "error", err)
		return
	}
	open := map[string]bool{}
	for _, record := range records {
		open[record.id] = true
	}
	for _, entry := range entries {
		if open[entry.Name()] || live[entry.Name()] {
			continue
		}
		if err := os.RemoveAll(filepath.Join(m.cfg.StateRoot, entry.Name())); err != nil {
			slog.Warn("browser folder cleanup deferred", "folder", entry.Name(), "error", err)
		}
	}
}

// Sweep closes the tabs of agents whose attempts ended, and stops a run's
// browser once no agent's tab is left in it or the run ended; an ended run's
// browser is forgotten. One sweep covers every way an attempt or a run ends.
func (m *Manager) Sweep(ctx context.Context) error {
	m.mu.Lock()
	browsers := make([]*runBrowser, 0, len(m.browsers))
	for _, b := range m.browsers {
		browsers = append(browsers, b)
	}
	m.mu.Unlock()
	var sweepErr error
	for _, b := range browsers {
		sweepErr = errors.Join(sweepErr, m.sweep(ctx, b))
	}
	return sweepErr
}

func (m *Manager) sweep(ctx context.Context, b *runBrowser) error {
	ended, err := m.cfg.Runs.Ended(ctx, b.runID)
	if err != nil {
		return err
	}
	b.mu.Lock()
	attempts := make([]string, 0, len(b.tabs))
	for attemptID := range b.tabs {
		attempts = append(attempts, attemptID)
	}
	b.mu.Unlock()
	var sweepErr error
	for _, attemptID := range attempts {
		active := false
		if !ended {
			active, err = m.cfg.Runs.AttemptActive(ctx, attemptID)
			if err != nil {
				sweepErr = errors.Join(sweepErr, err)
				continue
			}
		}
		if active {
			continue
		}
		b.mu.Lock()
		t := b.tabs[attemptID]
		delete(b.tabs, attemptID)
		b.mu.Unlock()
		if t != nil {
			t.close()
		}
	}
	b.ops.Lock()
	defer b.ops.Unlock()
	b.mu.Lock()
	s := b.session
	unused := len(b.tabs) == 0 && b.busy == 0
	b.mu.Unlock()
	if s != nil && (ended || unused) {
		stopCtx, cancel := context.WithTimeout(ctx, time.Minute)
		defer cancel()
		if err := m.stopSession(stopCtx, s); err != nil {
			return errors.Join(sweepErr, err)
		}
	}
	if ended {
		m.mu.Lock()
		b.mu.Lock()
		if b.session == nil && b.busy == 0 && m.browsers[b.runID] == b {
			delete(m.browsers, b.runID)
		}
		b.mu.Unlock()
		m.mu.Unlock()
	}
	return sweepErr
}
