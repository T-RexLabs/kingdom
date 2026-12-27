package runtimefs

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"kingdom/internal/providerlimits"
	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

type Store struct {
	db          *sql.DB
	root        string
	blobRoot    string
	tempRoot    string
	syncBlobDir func(string, blobDurability) error
	flushBatch  func(*securefs.Root) error
	// digest reads a tracked entry's content; tests count its calls.
	digest func(ctx context.Context, dir *securefs.Root, name, path, entryType string) (string, trackedfs.Metadata, securefs.FileIdentity, error)
}

type RunExecutionTarget struct {
	RunID               string
	TargetMode          string
	SourceRoot          string
	ExecutionRoot       string
	PublishRoot         string
	SourceSnapshotID    string
	TrustedSnapshotID   string
	PublishedSnapshotID string
	State               string
	CleanupCursor       string
	CreatedAt           string
	UpdatedAt           string
}

type ResponseOnlyWorkspaceCleanupCandidate struct {
	RunID     string
	AttemptID string
	MarkedAt  string
}

const executionTargetRemovalBatchSize = 128

type SnapshotRecord struct {
	SnapshotID       string
	RunID            string
	ParentSnapshotID string
	SnapshotKind     string
	CreatedAt        string
}

type SnapshotEntry struct {
	Path       string
	EntryType  string
	BlobID     string
	SizeBytes  int64
	ModeBits   int64
	ModifiedNS int64
}

type SnapshotDiffEntry struct {
	Path       string
	EntryType  string
	BlobID     string
	SizeBytes  int64
	ModeBits   int64
	ModifiedNS int64
}

type EnsureExecutionTargetRequest struct {
	RunID               string
	TargetMode          string
	SourceRoot          string
	ExecutionRoot       string
	PublishRoot         string
	SourceSnapshotID    string
	TrustedSnapshotID   string
	PublishedSnapshotID string
	State               string
	CreatedAt           string
	UpdatedAt           string
}

type CaptureSnapshotRequest struct {
	SnapshotID       string
	RunID            string
	ParentSnapshotID string
	SnapshotKind     string
	RootPath         string
	CreatedAt        string
	// Record is the captured folder's file record, if it keeps one.
	Record FileRecord
}

func NewStore(db *sql.DB, root string) (*Store, error) {
	if db == nil {
		return nil, fmt.Errorf("runtime fs database is required")
	}
	cleanRoot := strings.TrimSpace(root)
	if cleanRoot == "" {
		return nil, fmt.Errorf("runtime fs root is required")
	}
	cleanRoot = filepath.Clean(cleanRoot)
	blobRoot := filepath.Join(cleanRoot, "snapshot-blobs")
	tempRoot := filepath.Join(cleanRoot, "snapshot-tmp")
	for _, path := range []string{cleanRoot, blobRoot, tempRoot} {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return nil, fmt.Errorf("create runtime fs path %q: %w", path, err)
		}
	}
	store := &Store{db: db, root: cleanRoot, blobRoot: blobRoot, tempRoot: tempRoot, flushBatch: (*securefs.Root).FlushBatch, digest: digestTracked}
	store.syncBlobDir = store.syncBlobDirectoryOnDisk
	return store, nil
}

func (s *Store) RunTargetRoot(runID string) string {
	return filepath.Join(s.root, "run-targets", sanitizeToken(runID), "target")
}

func (s *Store) ResponseOnlyWorkspaceRoot(runID, attemptID string) string {
	if s == nil || strings.TrimSpace(s.root) == "" {
		return ""
	}
	relative, err := responseOnlyWorkspaceRelativePath(runID, attemptID)
	if err != nil {
		return ""
	}
	return filepath.Join(s.root, filepath.FromSlash(relative))
}

// PrepareResponseOnlyWorkspace records cleanup debt before resetting an
// attempt-scoped isolated copy path. It deliberately creates no execution
// target or filesystem snapshot rows.
func (s *Store) PrepareResponseOnlyWorkspace(ctx context.Context, runID, attemptID, markedAt string) (string, error) {
	if s == nil || s.db == nil || strings.TrimSpace(s.root) == "" {
		return "", fmt.Errorf("runtime fs store is required")
	}
	runID = strings.TrimSpace(runID)
	attemptID = strings.TrimSpace(attemptID)
	markedAt = strings.TrimSpace(markedAt)
	if runID == "" || attemptID == "" || markedAt == "" {
		return "", fmt.Errorf("run_id, attempt_id, and cleanup marker time are required")
	}
	if _, err := time.Parse(time.RFC3339Nano, markedAt); err != nil {
		return "", fmt.Errorf("parse response-only workspace cleanup marker time: %w", err)
	}
	result, err := s.db.ExecContext(ctx, `UPDATE attempt_executions
		SET response_only_workspace_cleanup_pending_at = ?, updated_at = ?
		WHERE attempt_id = ? AND run_id = ? AND execution_mode = 'provider_backed'
		  AND state IN ('queued', 'starting', 'running')`, markedAt, markedAt, attemptID, runID)
	if err != nil {
		return "", fmt.Errorf("mark response-only workspace cleanup pending: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return "", fmt.Errorf("read response-only workspace cleanup marker: %w", err)
	}
	if rows != 1 {
		return "", fmt.Errorf("attempt %q is not active for a response-only workspace", attemptID)
	}
	relative, err := responseOnlyWorkspaceRelativePath(runID, attemptID)
	if err != nil {
		return "", err
	}
	root, err := securefs.OpenRoot(s.root)
	if err != nil {
		return "", fmt.Errorf("open runtime fs root for response-only workspace: %w", err)
	}
	defer root.Close()
	if err := removeResponseOnlyWorkspaceTree(ctx, root, relative); err != nil {
		return "", err
	}
	if err := root.EnsureDir(relative, 0o700); err != nil {
		return "", fmt.Errorf("create response-only workspace: %w", err)
	}
	if err := root.SyncDir(filepath.Dir(relative)); err != nil {
		return "", fmt.Errorf("sync response-only workspace parent: %w", err)
	}
	return s.ResponseOnlyWorkspaceRoot(runID, attemptID), nil
}

// Private workspace cleanup follows durable terminalization and projection. It
// must not reserve an attempt ahead of its finalizer or cancellation handoff.
func (s *Store) ListPendingResponseOnlyWorkspaceCleanups(ctx context.Context, afterAttemptID string, limit int) ([]ResponseOnlyWorkspaceCleanupCandidate, error) {
	if s == nil || s.db == nil {
		return nil, fmt.Errorf("runtime fs store is required")
	}
	if limit <= 0 {
		return nil, fmt.Errorf("limit must be positive")
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ae.run_id, ae.attempt_id, ae.response_only_workspace_cleanup_pending_at
		FROM attempt_executions ae
		WHERE ae.attempt_id > ? AND ae.response_only_workspace_cleanup_pending_at IS NOT NULL
		  AND ae.state IN ('committed_success', 'committed_failure', 'committed_cancelled')
		  AND NOT EXISTS (
		    SELECT 1 FROM attempt_outbox ao WHERE ao.attempt_id = ae.attempt_id AND ao.status = 'pending'
		  )
		  AND NOT EXISTS (
		    SELECT 1 FROM attempt_cancel_outbox aco WHERE aco.attempt_id = ae.attempt_id AND aco.status = 'pending'
		  )
	ORDER BY ae.attempt_id ASC
	LIMIT ?`, strings.TrimSpace(afterAttemptID), limit)
	if err != nil {
		return nil, fmt.Errorf("list pending response-only workspace cleanups: %w", err)
	}
	defer rows.Close()
	candidates := make([]ResponseOnlyWorkspaceCleanupCandidate, 0, limit)
	for rows.Next() {
		var candidate ResponseOnlyWorkspaceCleanupCandidate
		if err := rows.Scan(&candidate.RunID, &candidate.AttemptID, &candidate.MarkedAt); err != nil {
			return nil, fmt.Errorf("scan response-only workspace cleanup candidate: %w", err)
		}
		candidates = append(candidates, candidate)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate response-only workspace cleanup candidates: %w", err)
	}
	return candidates, nil
}

func (s *Store) ClearResponseOnlyWorkspaceCleanupPending(ctx context.Context, attemptID, expectedMarkedAt, updatedAt string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("runtime fs store is required")
	}
	attemptID = strings.TrimSpace(attemptID)
	expectedMarkedAt = strings.TrimSpace(expectedMarkedAt)
	updatedAt = strings.TrimSpace(updatedAt)
	if attemptID == "" || expectedMarkedAt == "" || updatedAt == "" {
		return fmt.Errorf("attempt_id, expected marker time, and updated_at are required")
	}
	if _, err := time.Parse(time.RFC3339Nano, expectedMarkedAt); err != nil {
		return fmt.Errorf("parse expected response-only workspace cleanup marker time: %w", err)
	}
	if _, err := time.Parse(time.RFC3339Nano, updatedAt); err != nil {
		return fmt.Errorf("parse response-only workspace cleanup update time: %w", err)
	}
	_, err := s.db.ExecContext(ctx, `UPDATE attempt_executions
		SET response_only_workspace_cleanup_pending_at = NULL, updated_at = ?
		WHERE attempt_id = ? AND response_only_workspace_cleanup_pending_at = ?`, updatedAt, attemptID, expectedMarkedAt)
	if err != nil {
		return fmt.Errorf("clear response-only workspace cleanup marker: %w", err)
	}
	return nil
}

// RemoveResponseOnlyWorkspaceContext removes one attempt-scoped isolated copy without
// following provider-created links.
func (s *Store) RemoveResponseOnlyWorkspaceContext(ctx context.Context, runID, attemptID string) error {
	if s == nil || strings.TrimSpace(s.root) == "" {
		return fmt.Errorf("runtime fs store is required")
	}
	relative, err := responseOnlyWorkspaceRelativePath(runID, attemptID)
	if err != nil {
		return err
	}
	root, err := securefs.OpenRoot(s.root)
	if err != nil {
		return fmt.Errorf("open runtime fs root for response-only workspace cleanup: %w", err)
	}
	defer root.Close()
	if err := removeResponseOnlyWorkspaceTree(ctx, root, relative); err != nil {
		return err
	}
	if err := root.SyncDir(filepath.Dir(relative)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("sync response-only workspace cleanup: %w", err)
	}
	return nil
}

func responseOnlyWorkspaceRelativePath(runID, attemptID string) (string, error) {
	runID = strings.TrimSpace(runID)
	attemptID = strings.TrimSpace(attemptID)
	if runID == "" || attemptID == "" {
		return "", fmt.Errorf("run_id and attempt_id are required for a response-only workspace")
	}
	return filepath.ToSlash(filepath.Join("response-only", sanitizeToken(runID), sanitizeToken(attemptID))), nil
}

func removeResponseOnlyWorkspaceTree(ctx context.Context, root *securefs.Root, relative string) error {
	if err := root.RemoveTree(ctx, relative, executionTargetRemovalBatchSize); err != nil {
		return fmt.Errorf("remove stale response-only workspace: %w", err)
	}
	return nil
}

func (s *Store) EnsureExecutionTarget(ctx context.Context, req EnsureExecutionTargetRequest) (RunExecutionTarget, error) {
	if s == nil || s.db == nil {
		return RunExecutionTarget{}, fmt.Errorf("runtime fs store is required")
	}
	record := RunExecutionTarget{
		RunID:               strings.TrimSpace(req.RunID),
		TargetMode:          strings.TrimSpace(req.TargetMode),
		SourceRoot:          strings.TrimSpace(req.SourceRoot),
		ExecutionRoot:       strings.TrimSpace(req.ExecutionRoot),
		PublishRoot:         strings.TrimSpace(req.PublishRoot),
		SourceSnapshotID:    strings.TrimSpace(req.SourceSnapshotID),
		TrustedSnapshotID:   strings.TrimSpace(req.TrustedSnapshotID),
		PublishedSnapshotID: strings.TrimSpace(req.PublishedSnapshotID),
		State:               firstNonEmpty(strings.TrimSpace(req.State), "trusted"),
		CreatedAt:           strings.TrimSpace(req.CreatedAt),
		UpdatedAt:           strings.TrimSpace(req.UpdatedAt),
	}
	if record.RunID == "" || record.TargetMode == "" || record.ExecutionRoot == "" || record.CreatedAt == "" || record.UpdatedAt == "" {
		return RunExecutionTarget{}, fmt.Errorf("execution target fields are required")
	}
	if err := os.MkdirAll(record.ExecutionRoot, 0o755); err != nil {
		return RunExecutionTarget{}, fmt.Errorf("create execution root: %w", err)
	}
	_, err := s.db.ExecContext(ctx, `
INSERT INTO run_execution_targets (run_id, target_mode, source_root, execution_root, publish_root, source_snapshot_id, trusted_snapshot_id, published_snapshot_id, state, created_at, updated_at)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
ON CONFLICT(run_id) DO UPDATE SET
  target_mode = excluded.target_mode,
  source_root = excluded.source_root,
  execution_root = excluded.execution_root,
  publish_root = excluded.publish_root,
  source_snapshot_id = CASE WHEN TRIM(run_execution_targets.source_snapshot_id) = '' THEN excluded.source_snapshot_id ELSE run_execution_targets.source_snapshot_id END,
  trusted_snapshot_id = CASE WHEN TRIM(excluded.trusted_snapshot_id) = '' THEN run_execution_targets.trusted_snapshot_id ELSE excluded.trusted_snapshot_id END,
  published_snapshot_id = CASE WHEN TRIM(excluded.published_snapshot_id) = '' THEN run_execution_targets.published_snapshot_id ELSE excluded.published_snapshot_id END,
  state = excluded.state,
  cleanup_cursor = CASE WHEN excluded.state = 'unknown' THEN run_execution_targets.cleanup_cursor ELSE '' END,
  updated_at = excluded.updated_at`,
		record.RunID,
		record.TargetMode,
		record.SourceRoot,
		record.ExecutionRoot,
		record.PublishRoot,
		record.SourceSnapshotID,
		record.TrustedSnapshotID,
		record.PublishedSnapshotID,
		record.State,
		record.CreatedAt,
		record.UpdatedAt,
	)
	if err != nil {
		return RunExecutionTarget{}, fmt.Errorf("upsert execution target: %w", err)
	}
	return s.GetExecutionTarget(ctx, record.RunID)
}

func (s *Store) GetExecutionTarget(ctx context.Context, runID string) (RunExecutionTarget, error) {
	if s == nil || s.db == nil {
		return RunExecutionTarget{}, fmt.Errorf("runtime fs store is required")
	}
	var record RunExecutionTarget
	err := s.db.QueryRowContext(ctx, `SELECT run_id, target_mode, source_root, execution_root, publish_root, source_snapshot_id, trusted_snapshot_id, published_snapshot_id, state, cleanup_cursor, created_at, updated_at FROM run_execution_targets WHERE run_id = ?`, strings.TrimSpace(runID)).Scan(
		&record.RunID,
		&record.TargetMode,
		&record.SourceRoot,
		&record.ExecutionRoot,
		&record.PublishRoot,
		&record.SourceSnapshotID,
		&record.TrustedSnapshotID,
		&record.PublishedSnapshotID,
		&record.State,
		&record.CleanupCursor,
		&record.CreatedAt,
		&record.UpdatedAt,
	)
	if err != nil {
		return RunExecutionTarget{}, err
	}
	return record, nil
}

func (s *Store) UpdateExecutionTargetState(ctx context.Context, runID, state, trustedSnapshotID, publishedSnapshotID, updatedAt string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("runtime fs store is required")
	}
	_, err := s.db.ExecContext(ctx, `
UPDATE run_execution_targets
SET state = ?,
    trusted_snapshot_id = CASE WHEN TRIM(?) = '' THEN trusted_snapshot_id ELSE ? END,
    published_snapshot_id = CASE WHEN TRIM(?) = '' THEN published_snapshot_id ELSE ? END,
    cleanup_cursor = CASE WHEN ? = 'unknown' THEN cleanup_cursor ELSE '' END,
    updated_at = ?
WHERE run_id = ?`, strings.TrimSpace(state), strings.TrimSpace(trustedSnapshotID), strings.TrimSpace(trustedSnapshotID), strings.TrimSpace(publishedSnapshotID), strings.TrimSpace(publishedSnapshotID), strings.TrimSpace(state), strings.TrimSpace(updatedAt), strings.TrimSpace(runID))
	if err != nil {
		return fmt.Errorf("update execution target state: %w", err)
	}
	return nil
}

func (s *Store) UpdateExecutionTargetCleanupCursor(ctx context.Context, runID, cursor string) error {
	if s == nil || s.db == nil {
		return fmt.Errorf("runtime fs store is required")
	}
	result, err := s.db.ExecContext(ctx, `
UPDATE run_execution_targets
SET cleanup_cursor = ?
WHERE run_id = ? AND state = 'unknown'`, cursor, strings.TrimSpace(runID))
	if err != nil {
		return fmt.Errorf("persist execution target cleanup cursor: %w", err)
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("verify execution target cleanup cursor: %w", err)
	}
	if updated != 1 {
		return fmt.Errorf("execution target %q is not quarantined for cleanup", strings.TrimSpace(runID))
	}
	return nil
}

// RecoverQuarantinedExecutionTarget securely discards an unsafe provider-owned
// direct target, then recreates it from trusted runtime-owned bytes. Terminal
// attempt and target records are the durable quarantine evidence; provider
// filesystem content is never retained.
func (s *Store) RecoverQuarantinedExecutionTarget(ctx context.Context, runID, restoredAt string) (RunExecutionTarget, error) {
	record, err := s.GetExecutionTarget(ctx, runID)
	if err != nil {
		return RunExecutionTarget{}, fmt.Errorf("load quarantined execution target: %w", err)
	}
	if strings.TrimSpace(record.State) != "unknown" {
		return record, nil
	}
	if strings.TrimSpace(record.TargetMode) != "direct" || filepath.Clean(record.ExecutionRoot) != filepath.Clean(s.RunTargetRoot(record.RunID)) {
		return RunExecutionTarget{}, fmt.Errorf("quarantined execution target is not a runtime-owned direct target")
	}
	if strings.TrimSpace(record.TrustedSnapshotID) == "" {
		return RunExecutionTarget{}, fmt.Errorf("quarantined execution target has no trusted snapshot")
	}
	quiescent, err := s.runGuardiansQuiescent(ctx, record.RunID)
	if err != nil {
		return RunExecutionTarget{}, err
	}
	if !quiescent {
		return RunExecutionTarget{}, fmt.Errorf("quarantined execution target recovery is waiting for provider process quiescence")
	}
	if err := s.RecoverMissingSnapshotBlobs(ctx, record.TrustedSnapshotID, record.PublishRoot, record.SourceRoot); err != nil {
		return RunExecutionTarget{}, fmt.Errorf("recover trusted snapshot blobs: %w", err)
	}

	runRoot, err := securefs.OpenRoot(filepath.Dir(s.RunTargetRoot(record.RunID)))
	if err != nil {
		return RunExecutionTarget{}, fmt.Errorf("open runtime target root: %w", err)
	}
	defer runRoot.Close()
	progress, err := runRoot.RemoveTreeBatch("target", record.CleanupCursor, executionTargetRemovalBatchSize)
	if err != nil {
		return RunExecutionTarget{}, fmt.Errorf("discard unsafe execution target: %w", err)
	}
	if err := s.UpdateExecutionTargetCleanupCursor(ctx, record.RunID, progress.Cursor); err != nil {
		return RunExecutionTarget{}, err
	}
	record.CleanupCursor = progress.Cursor
	if !progress.Complete {
		return record, nil
	}
	if err := runRoot.EnsureDir("target", 0o755); err != nil {
		return RunExecutionTarget{}, fmt.Errorf("create fresh execution target: %w", err)
	}
	if err := runRoot.SyncDir("."); err != nil {
		return RunExecutionTarget{}, fmt.Errorf("sync fresh execution target root: %w", err)
	}
	if err := s.RemoveFileRecord(s.RunFolderRecord(record.RunID)); err != nil {
		return RunExecutionTarget{}, err
	}
	if err := s.RestoreSnapshot(ctx, record.TrustedSnapshotID, record.ExecutionRoot, s.RunFolderRecord(record.RunID)); err != nil {
		return RunExecutionTarget{}, fmt.Errorf("restore fresh execution target: %w", err)
	}
	if err := s.UpdateExecutionTargetState(ctx, record.RunID, "trusted", record.TrustedSnapshotID, "", restoredAt); err != nil {
		return RunExecutionTarget{}, err
	}
	record.State = "trusted"
	record.UpdatedAt = strings.TrimSpace(restoredAt)
	return record, nil
}

func (s *Store) runGuardiansQuiescent(ctx context.Context, runID string) (bool, error) {
	var pending int
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1
		FROM provider_process_guards ppg
		JOIN attempt_executions ae ON ae.attempt_id = ppg.attempt_id
		WHERE ae.run_id = ? AND ppg.lifecycle <> 'quiescent'
	) OR EXISTS(SELECT 1 FROM preview_service_instances WHERE run_id = ? AND quiescent_at IS NULL)`, strings.TrimSpace(runID), strings.TrimSpace(runID)).Scan(&pending); err != nil {
		return false, fmt.Errorf("load direct target guardian quiescence: %w", err)
	}
	return pending == 0, nil
}

func (s *Store) CaptureSnapshot(ctx context.Context, req CaptureSnapshotRequest) (SnapshotRecord, error) {
	if s == nil || s.db == nil {
		return SnapshotRecord{}, fmt.Errorf("runtime fs store is required")
	}
	record := SnapshotRecord{
		SnapshotID:       strings.TrimSpace(req.SnapshotID),
		RunID:            strings.TrimSpace(req.RunID),
		ParentSnapshotID: strings.TrimSpace(req.ParentSnapshotID),
		SnapshotKind:     strings.TrimSpace(req.SnapshotKind),
		CreatedAt:        strings.TrimSpace(req.CreatedAt),
	}
	rootPath := strings.TrimSpace(req.RootPath)
	if record.SnapshotID == "" || record.RunID == "" || record.SnapshotKind == "" || record.CreatedAt == "" || rootPath == "" {
		return SnapshotRecord{}, fmt.Errorf("snapshot capture fields are required")
	}
	index, err := s.newWorkspaceIndex(ctx)
	if err != nil {
		return SnapshotRecord{}, err
	}
	defer index.Close()
	parentDepth, err := s.loadSnapshotIndex(ctx, index, 0, record.ParentSnapshotID)
	if err != nil {
		return SnapshotRecord{}, err
	}
	compact := parentDepth >= providerlimits.SnapshotLineageDepth
	if compact {
		// A full manifest cuts the immutable overlay chain without changing the
		// snapshot's resolved filesystem state.
		record.ParentSnapshotID = ""
	}
	secureRoot, err := securefs.OpenRoot(rootPath)
	if err != nil {
		return SnapshotRecord{}, fmt.Errorf("open snapshot root: %w", err)
	}
	defer secureRoot.Close()
	// Index metadata privately during filesystem I/O; publish only after every
	// blob is durable. Neither the parent nor current tree lives in a Go map.
	insertEntry := func(entry SnapshotEntry) error {
		return index.put(ctx, 1, entry)
	}
	verifier, err := s.newBlobVerifier()
	if err != nil {
		return SnapshotRecord{}, err
	}
	defer verifier.root.Close()
	var published []string
	files := openFileRecord(ctx, req.Record, secureRoot, true)
	defer files.Close()
	err = trackedfs.VisitTrackedEntriesRoot(ctx, secureRoot, func(tracked trackedfs.TrackedEntry) error {
		path := tracked.RelativePath
		entryType, err := trackedfs.RecordedType(secureRoot, path, tracked.Type)
		if err != nil {
			return err
		}
		base, hasBase, err := index.get(ctx, 0, path)
		if err != nil {
			return err
		}
		if hasBase {
			if err := index.remove(ctx, 0, path); err != nil {
				return err
			}
		}
		if entryType == "" {
			// What cannot be recorded is no deletion of what it replaced, so the
			// saved entry stays.
			if hasBase && compact && base.EntryType != "delete" {
				return insertEntry(base)
			}
			return nil
		}
		blobID, metadata, err := s.readTracked(ctx, files, tracked, path, entryType)
		if err != nil {
			return err
		}
		if hasBase && base.EntryType == entryType && sameSnapshotContentAndMode(base, blobID, metadata) {
			if compact {
				return insertEntry(base)
			}
			return nil
		}
		exists, err := verifier.verify(ctx, blobID, metadata.SizeBytes)
		if err != nil {
			return err
		}
		if !exists {
			var stored bool
			blobID, metadata, stored, err = s.writeBlobFromTracked(ctx, tracked.Dir, tracked.Name, path, entryType, blobID, blobInBatch)
			if err != nil {
				return err
			}
			if stored {
				published = append(published, blobID)
			}
		}
		return insertEntry(SnapshotEntry{
			Path:       path,
			EntryType:  entryType,
			BlobID:     blobID,
			SizeBytes:  metadata.SizeBytes,
			ModeBits:   metadata.ModeBits,
			ModifiedNS: metadata.ModifiedNS,
		})
	})
	if err != nil {
		return SnapshotRecord{}, err
	}
	if err := index.visit(ctx, 0, func(e SnapshotEntry) error {
		if e.EntryType == "delete" {
			return nil
		}
		return insertEntry(SnapshotEntry{Path: e.Path, EntryType: "delete"})
	}); err != nil {
		return SnapshotRecord{}, err
	}
	// Also covers blobs that an interrupted capture stored but never flushed.
	if err := s.flushBatch(verifier.root); err != nil {
		return SnapshotRecord{}, errors.Join(fmt.Errorf("flush snapshot blobs: %w", err), s.removeBlobs(published))
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return SnapshotRecord{}, fmt.Errorf("begin snapshot transaction: %w", err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO filesystem_snapshots (snapshot_id, run_id, parent_snapshot_id, snapshot_kind, created_at) VALUES (?, ?, NULLIF(?, ''), ?, ?)`, record.SnapshotID, record.RunID, record.ParentSnapshotID, record.SnapshotKind, record.CreatedAt); err != nil {
		return SnapshotRecord{}, fmt.Errorf("insert snapshot: %w", err)
	}
	entryStmt, err := tx.PrepareContext(ctx, `INSERT INTO filesystem_snapshot_entries (snapshot_id, path, entry_type, blob_id, size_bytes, mode_bits, mtime_ns) VALUES (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return SnapshotRecord{}, err
	}
	defer entryStmt.Close()
	blobStmt, err := tx.PrepareContext(ctx, `INSERT OR IGNORE INTO filesystem_blobs (blob_id, size_bytes, created_at) VALUES (?, ?, ?)`)
	if err != nil {
		return SnapshotRecord{}, err
	}
	defer blobStmt.Close()
	err = index.visit(ctx, 1, func(entry SnapshotEntry) error {
		if _, err := entryStmt.ExecContext(ctx, record.SnapshotID, entry.Path, entry.EntryType, entry.BlobID, entry.SizeBytes, entry.ModeBits, entry.ModifiedNS); err != nil {
			return fmt.Errorf("insert snapshot entry %q: %w", entry.Path, err)
		}
		if entry.EntryType != "delete" {
			if _, err := blobStmt.ExecContext(ctx, entry.BlobID, entry.SizeBytes, record.CreatedAt); err != nil {
				return fmt.Errorf("insert snapshot blob %q: %w", entry.BlobID, err)
			}
		}
		return nil
	})
	if err != nil {
		return SnapshotRecord{}, err
	}
	if err := tx.Commit(); err != nil {
		return SnapshotRecord{}, fmt.Errorf("commit snapshot transaction: %w", err)
	}
	files.commit()
	return record, nil
}

func (s *Store) snapshotLineage(ctx context.Context, snapshotID string) ([]string, error) {
	currentSnapshotID := strings.TrimSpace(snapshotID)
	lineage := make([]string, 0, providerlimits.SnapshotLineageDepth)
	seen := make(map[string]struct{}, providerlimits.SnapshotLineageDepth)
	for currentSnapshotID != "" {
		if len(lineage) >= providerlimits.SnapshotLineageDepth {
			return nil, &providerlimits.DepthExceededError{Resource: "snapshot lineage", Limit: providerlimits.SnapshotLineageDepth}
		}
		if _, exists := seen[currentSnapshotID]; exists {
			return nil, fmt.Errorf("snapshot lineage cycle at %q", currentSnapshotID)
		}
		seen[currentSnapshotID] = struct{}{}
		lineage = append(lineage, currentSnapshotID)

		var parentSnapshotID string
		if err := s.db.QueryRowContext(ctx, `SELECT COALESCE(parent_snapshot_id, '') FROM filesystem_snapshots WHERE snapshot_id = ?`, currentSnapshotID).Scan(&parentSnapshotID); err != nil {
			return nil, fmt.Errorf("load snapshot %q: %w", currentSnapshotID, err)
		}
		currentSnapshotID = strings.TrimSpace(parentSnapshotID)
	}
	return lineage, nil
}

func (s *Store) CountChangesAgainstSnapshot(ctx context.Context, rootPath, snapshotID string, record FileRecord) (int, error) {
	index, err := s.newWorkspaceIndex(ctx)
	if err != nil {
		return 0, err
	}
	defer index.Close()
	if _, err := s.loadSnapshotIndex(ctx, index, 0, snapshotID); err != nil {
		return 0, err
	}
	secureRoot, err := securefs.OpenRoot(rootPath)
	if err != nil {
		return 0, fmt.Errorf("open change-count root: %w", err)
	}
	defer secureRoot.Close()
	files := openFileRecord(ctx, record, secureRoot, false)
	defer files.Close()
	count := 0
	err = trackedfs.VisitTrackedEntriesRoot(ctx, secureRoot, func(tracked trackedfs.TrackedEntry) error {
		path := tracked.RelativePath
		entryType, err := trackedfs.RecordedType(secureRoot, path, tracked.Type)
		if err != nil {
			return err
		}
		base, ok, err := index.get(ctx, 0, path)
		if err != nil {
			return err
		}
		if ok {
			if err := index.remove(ctx, 0, path); err != nil {
				return err
			}
		}
		if entryType == "" {
			return nil // CaptureSnapshot sees no change here either.
		}
		blobID, metadata, err := s.readTracked(ctx, files, tracked, path, entryType)
		if err != nil {
			return err
		}
		if ok && base.EntryType == entryType && sameSnapshotContentAndMode(base, blobID, metadata) {
			return nil
		}
		count++
		return nil
	})
	if err != nil {
		return 0, err
	}
	var deleted int
	if err := index.tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM entries WHERE space = 0 AND entry_type <> 'delete'`).Scan(&deleted); err != nil {
		return 0, err
	}
	return count + deleted, nil
}

// RestoreSnapshot makes the tracked content of a run-owned workspace match the
// snapshot. Anything else in the place of a saved file or link is removed,
// directories included, and nothing is followed. The result is durable when it
// returns.
func (s *Store) RestoreSnapshot(ctx context.Context, snapshotID, rootPath string, record FileRecord) error {
	index, err := s.newWorkspaceIndex(ctx)
	if err != nil {
		return err
	}
	defer index.Close()
	if _, err := s.loadSnapshotIndex(ctx, index, 0, snapshotID); err != nil {
		return err
	}
	secureRoot, err := securefs.OpenRoot(rootPath)
	if err != nil {
		return fmt.Errorf("open restore root: %w", err)
	}
	defer secureRoot.Close()
	files := openFileRecord(ctx, record, secureRoot, true)
	defer files.Close()
	// One walk settles what is there. Everything the snapshot does not contain
	// goes first; where case is ignored, such an entry can be a saved file under
	// another spelling. What already matches is taken off the index, so only
	// what is missing or different is written below.
	if err := trackedfs.VisitTrackedEntriesRoot(ctx, secureRoot, func(entry trackedfs.TrackedEntry) error {
		path := entry.RelativePath
		expected, required, err := index.get(ctx, 0, path)
		if err != nil {
			return err
		}
		if !required || expected.EntryType == "delete" {
			if err := entry.Dir.RemoveEntryIfIdentity(entry.Name, entry.Type, entry.Identity); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return fmt.Errorf("remove leftover %q: %w", path, err)
			}
			return nil
		}
		if !holdsRecordedType(entry.Type, expected.EntryType) {
			return nil
		}
		blobID, metadata, err := s.readTracked(ctx, files, entry, path, expected.EntryType)
		if err != nil {
			return nil // Written below, as anything else that is not the saved entry.
		}
		if sameSnapshotContentAndMode(expected, blobID, metadata) {
			return index.remove(ctx, 0, path)
		}
		return nil
	}); err != nil {
		return err
	}
	blobs, err := s.openBlobReader()
	if err != nil {
		return err
	}
	defer blobs.Close()
	folders := newFolderCursor(secureRoot)
	defer folders.Close()
	var written []string
	if err := index.visit(ctx, 0, func(entry SnapshotEntry) error {
		if entry.EntryType == "delete" {
			return nil
		}
		dir, name := folders.folder(entry.Path)
		if current, err := dir.ReadEntry(name); err == nil && current.Type == securefs.EntryTypeDirectory {
			// Canonical bytes must be valid before a directory in the file's
			// place is given up for them.
			if _, err := blobs.copy(ctx, entry.BlobID, io.Discard); err != nil {
				return err
			}
			if err := dir.RemoveTree(ctx, name, executionTargetRemovalBatchSize); err != nil {
				return fmt.Errorf("remove directory in place of %q: %w", entry.Path, err)
			}
		}
		if err := writeSnapshotEntry(ctx, blobs, entry, dir, name, dir.ReplaceRegularFromInBatch); err != nil {
			return fmt.Errorf("write restored entry %q: %w", entry.Path, err)
		}
		written = append(written, entry.Path)
		return nil
	}); err != nil {
		return err
	}
	if err := s.flushBatch(secureRoot); err != nil {
		// What was written may only be in memory, and a later restore must not
		// take it for the saved content.
		var removeErrs []error
		for _, path := range written {
			if removeErr := secureRoot.RemoveEntry(path); removeErr != nil && !errors.Is(removeErr, fs.ErrNotExist) {
				removeErrs = append(removeErrs, removeErr)
			}
		}
		return errors.Join(fmt.Errorf("flush restored files: %w", err), errors.Join(removeErrs...))
	}
	files.commit()
	return nil
}

// holdsRecordedType reports whether an entry of type found can hold a saved
// entry of type recorded.
func holdsRecordedType(found securefs.EntryType, recorded string) bool {
	switch recorded {
	case trackedfs.TypeFile:
		return found == securefs.EntryTypeRegular
	case trackedfs.TypeLink:
		return found == securefs.EntryTypeSymlink
	}
	return false
}

// RecoverMissingSnapshotBlobs stores again each blob of the snapshot that is
// missing, from the first source that still holds its content. A snapshot
// already holds these blobs, so each is durable before the next one is read.
func (s *Store) RecoverMissingSnapshotBlobs(ctx context.Context, snapshotID string, sourceRoots ...string) error {
	return s.VisitSnapshotManifest(ctx, snapshotID, func(entry SnapshotEntry) error {
		path := entry.Path
		if err := ctx.Err(); err != nil {
			return err
		}
		hasBlob, err := s.hasBlob(entry.BlobID)
		if err != nil {
			return err
		}
		if hasBlob {
			return nil
		}
		recovered := false
		for _, sourceRoot := range sourceRoots {
			if strings.TrimSpace(sourceRoot) == "" {
				continue
			}
			root, openErr := securefs.OpenRoot(sourceRoot)
			if openErr != nil {
				continue
			}
			blobID, metadata, _, readErr := s.writeBlobFromTracked(ctx, root, path, path, entry.EntryType, entry.BlobID, blobDurable)
			closeErr := root.Close()
			if readErr != nil {
				if err := ctx.Err(); err != nil {
					return err
				}
				continue
			}
			if closeErr != nil {
				return fmt.Errorf("close snapshot recovery source: %w", closeErr)
			}
			if metadata.SizeBytes != entry.SizeBytes {
				continue
			}
			if blobID != entry.BlobID {
				return fmt.Errorf("recovered snapshot blob mismatch for %q", path)
			}
			recovered = true
			break
		}
		if !recovered {
			return fmt.Errorf("recover missing snapshot blob %q for %q: no source matched its digest", entry.BlobID, path)
		}
		return nil
	})
}

func (s *Store) hasBlob(blobID string) (bool, error) {
	trimmedBlobID := strings.TrimSpace(blobID)
	blobPath, err := s.blobPath(trimmedBlobID)
	if err != nil {
		return false, err
	}
	if _, err := os.Stat(blobPath); err == nil {
		return true, nil
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("stat blob %q: %w", trimmedBlobID, err)
	}
	return false, nil
}

// CopyBlob streams canonical bytes, verifying both stable identity and digest.
// The destination must remain staged until this method succeeds.
func (s *Store) CopyBlob(ctx context.Context, blobID string, dst io.Writer) (int64, error) {
	blobs, err := s.openBlobReader()
	if err != nil {
		return 0, err
	}
	defer blobs.Close()
	return blobs.copy(ctx, blobID, dst)
}

func validateBlobID(blobID string) error {
	decoded, err := hex.DecodeString(blobID)
	if err != nil || len(decoded) != sha256.Size || hex.EncodeToString(decoded) != blobID {
		return fmt.Errorf("invalid blob id %q", blobID)
	}
	return nil
}

func (s *Store) blobPath(blobID string) (string, error) {
	if err := validateBlobID(blobID); err != nil {
		return "", err
	}
	return filepath.Join(s.blobRoot, blobID[:2], blobID[2:4], blobID), nil
}

// blobDurability is when a stored blob survives a power loss.
type blobDurability int

const (
	// blobInBatch is once the store's flushBatch has returned, for a blob no
	// snapshot holds yet.
	blobInBatch blobDurability = iota
	// blobDurable is as soon as it is stored, for a blob a snapshot holds.
	blobDurable
)

// writeBlobFromTracked stores the entry that name reaches below dir; path is
// its place in the workspace. It reports whether it gave the blob its name. A
// stored blob is kept only while its bytes match its name. One that does not,
// as a power loss during a batch can leave it, is replaced.
func (s *Store) writeBlobFromTracked(ctx context.Context, dir *securefs.Root, name, path, entryType, expectedDigest string, level blobDurability) (string, trackedfs.Metadata, bool, error) {
	tempFile, err := os.CreateTemp(s.tempRoot, "blob-*")
	if err != nil {
		return "", trackedfs.Metadata{}, false, fmt.Errorf("create temp blob: %w", err)
	}
	tempPath := tempFile.Name()
	committed := false
	defer func() {
		_ = tempFile.Close()
		if !committed {
			_ = os.Remove(tempPath)
		}
	}()
	blobID, metadata, _, err := copyTracked(ctx, dir, name, path, entryType, tempFile)
	if err != nil {
		return "", trackedfs.Metadata{}, false, err
	}
	if expectedDigest != "" && blobID != expectedDigest {
		return "", trackedfs.Metadata{}, false, fmt.Errorf("tracked file %q: digest mismatch", path)
	}
	blobPath, err := s.blobPath(blobID)
	if err != nil {
		return "", trackedfs.Metadata{}, false, err
	}
	state, err := s.storedBlob(ctx, blobID)
	if err != nil {
		return "", trackedfs.Metadata{}, false, err
	}
	published := false
	if state != blobIntact {
		// A damaged blob may be one a snapshot holds, so its name only takes
		// bytes that are already durable.
		syncFile := securefs.SyncFileInBatch
		if level == blobDurable || state == blobDamaged {
			syncFile = (*os.File).Sync
		}
		if err := syncFile(tempFile); err != nil {
			return "", trackedfs.Metadata{}, false, fmt.Errorf("sync temp blob for %q: %w", path, err)
		}
		if err := tempFile.Close(); err != nil {
			return "", trackedfs.Metadata{}, false, fmt.Errorf("close temp blob for %q: %w", path, err)
		}
		if err := s.ensureBlobDirectory(blobID, level); err != nil {
			return "", trackedfs.Metadata{}, false, fmt.Errorf("create blob directory %q: %w", blobID, err)
		}
		publish := securefs.RenameNoReplace // another capture may store it meanwhile
		if state == blobDamaged {
			publish = os.Rename
		}
		err := publish(tempPath, blobPath)
		switch {
		case err == nil:
			committed, published = true, true
		case errors.Is(err, fs.ErrExist):
			if again, againErr := s.storedBlob(ctx, blobID); againErr != nil || again != blobIntact {
				return "", trackedfs.Metadata{}, false, fmt.Errorf("commit blob %q: %w", blobID, err)
			}
		default:
			return "", trackedfs.Metadata{}, false, fmt.Errorf("commit blob %q: %w", blobID, err)
		}
	}
	if err := s.syncBlobDirectory(blobID, level); err != nil {
		return "", trackedfs.Metadata{}, false, err
	}
	return blobID, metadata, published, nil
}

// blobState is what holds a blob's name.
type blobState int

const (
	blobAbsent blobState = iota
	blobIntact
	// blobDamaged is a file whose bytes do not match its name.
	blobDamaged
)

// storedBlob reports what holds the blob's name. Anything else than a file
// there is an error.
func (s *Store) storedBlob(ctx context.Context, blobID string) (blobState, error) {
	_, err := s.CopyBlob(ctx, blobID, io.Discard)
	switch {
	case err == nil:
		return blobIntact, nil
	case errors.Is(err, fs.ErrNotExist):
		return blobAbsent, nil
	case errors.Is(err, errBlobMismatch):
		return blobDamaged, nil
	}
	return blobAbsent, err
}

// removeBlobs removes blobs a capture stored when its batch could not be made
// durable: their bytes may only be in memory, and a later capture must not
// take them for stored ones.
func (s *Store) removeBlobs(blobIDs []string) error {
	var errs []error
	for _, blobID := range blobIDs {
		path, err := s.blobPath(blobID)
		if err == nil {
			err = os.Remove(path)
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Store) syncBlobDirectory(blobID string, level blobDurability) error {
	if s.syncBlobDir == nil {
		return s.syncBlobDirectoryOnDisk(blobID, level)
	}
	return s.syncBlobDir(blobID, level)
}

func (s *Store) ensureBlobDirectory(blobID string, level blobDurability) error {
	if _, err := s.blobPath(blobID); err != nil {
		return err
	}
	root, err := securefs.OpenRoot(s.blobRoot)
	if err != nil {
		return fmt.Errorf("open snapshot blob root: %w", err)
	}
	defer root.Close()
	path := filepath.Join(blobID[:2], blobID[2:4])
	ensure := root.EnsureDirInBatch
	if level == blobDurable {
		ensure = root.EnsureDir
	}
	if err := ensure(path, 0o755); err != nil {
		return fmt.Errorf("create snapshot blob directory for %q: %w", blobID, err)
	}
	return nil
}

func (s *Store) syncBlobDirectoryOnDisk(blobID string, level blobDurability) error {
	if _, err := s.blobPath(blobID); err != nil {
		return err
	}
	root, err := securefs.OpenRoot(s.blobRoot)
	if err != nil {
		return fmt.Errorf("open snapshot blob root: %w", err)
	}
	defer root.Close()
	path := filepath.Join(blobID[:2], blobID[2:4])
	sync := root.SyncDirInBatch
	if level == blobDurable {
		sync = root.SyncDir
	}
	if err := sync(path); err != nil {
		return fmt.Errorf("sync snapshot blob directory for %q: %w", blobID, err)
	}
	return nil
}

func digestTracked(ctx context.Context, dir *securefs.Root, name, path, entryType string) (string, trackedfs.Metadata, securefs.FileIdentity, error) {
	return copyTracked(ctx, dir, name, path, entryType, io.Discard)
}

// copyTracked copies the bytes of a file or the target text of a link that name
// reaches below dir, and returns their digest, and for a file the identity it
// had while it was read. It fails when name holds anything else than entryType.
// path is the entry's place in the workspace, for errors.
func copyTracked(ctx context.Context, dir *securefs.Root, name, path, entryType string, dst io.Writer) (string, trackedfs.Metadata, securefs.FileIdentity, error) {
	if entryType == trackedfs.TypeLink {
		target, err := dir.ReadLink(name)
		if err != nil {
			return "", trackedfs.Metadata{}, securefs.FileIdentity{}, fmt.Errorf("read tracked link %q: %w", path, err)
		}
		if _, err := io.WriteString(dst, target); err != nil {
			return "", trackedfs.Metadata{}, securefs.FileIdentity{}, fmt.Errorf("copy tracked link %q: %w", path, err)
		}
		digest := sha256.Sum256([]byte(target))
		return hex.EncodeToString(digest[:]), trackedfs.Metadata{SizeBytes: int64(len(target)), ModeBits: trackedfs.LinkModeBits}, securefs.FileIdentity{}, nil
	}
	identity, info, err := dir.CopyRegular(ctx, name, dst)
	if err != nil {
		return "", trackedfs.Metadata{}, securefs.FileIdentity{}, fmt.Errorf("read tracked file %q: %w", path, err)
	}
	return identity.ContentSHA256, trackedfs.MetadataFromInfo(info), identity, nil
}

// writeSnapshotEntry puts a saved file or link at name below dir, with
// writeFile (one of dir's write methods) for a file.
func writeSnapshotEntry(ctx context.Context, blobs *blobReader, entry SnapshotEntry, dir *securefs.Root, name string, writeFile func(context.Context, string, func(io.Writer) error, fs.FileMode, fs.FileMode, time.Time) error) error {
	produce := func(dst io.Writer) error { return copySnapshotBlob(ctx, blobs, entry, dst) }
	if entry.EntryType == trackedfs.TypeLink {
		var target strings.Builder
		if err := produce(&target); err != nil {
			return err
		}
		return dir.ReplaceLink(name, target.String(), 0o755)
	}
	return writeFile(ctx, name, produce, os.FileMode(entry.ModeBits), 0o755, time.Unix(0, entry.ModifiedNS))
}

func validateSnapshotEntry(entry SnapshotEntry) error {
	if !fs.ValidPath(entry.Path) || entry.Path == "." || (entry.EntryType != trackedfs.TypeFile && entry.EntryType != trackedfs.TypeLink && entry.EntryType != "delete") || entry.SizeBytes < 0 {
		return fmt.Errorf("invalid snapshot entry %q", entry.Path)
	}
	if entry.EntryType == "delete" {
		return nil
	}
	digest, err := hex.DecodeString(entry.BlobID)
	if err != nil || len(digest) != sha256.Size || hex.EncodeToString(digest) != entry.BlobID {
		return fmt.Errorf("invalid snapshot digest for %q", entry.Path)
	}
	return nil
}

func copySnapshotBlob(ctx context.Context, blobs *blobReader, entry SnapshotEntry, dst io.Writer) error {
	n, err := blobs.copy(ctx, entry.BlobID, dst)
	if err != nil {
		return err
	}
	if n != entry.SizeBytes {
		return fmt.Errorf("read blob %q: size mismatch", entry.BlobID)
	}
	return nil
}

func sameSnapshotContentAndMode(entry SnapshotEntry, blobID string, metadata trackedfs.Metadata) bool {
	return entry.BlobID == blobID && entry.ModeBits == metadata.ModeBits
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		trimmed := strings.TrimSpace(value)
		if trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func sanitizeToken(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "runtime"
	}
	var b strings.Builder
	for _, r := range trimmed {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	cleaned := strings.Trim(b.String(), "_")
	if cleaned == "" {
		return "runtime"
	}
	return cleaned
}
