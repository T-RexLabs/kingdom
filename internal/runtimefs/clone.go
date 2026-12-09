package runtimefs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

// ErrCloneSourceChanged reports that the source changed while it was cloned.
// The copy holds what was cloned so far; the caller discards it and tries again.
var ErrCloneSourceChanged = errors.New("clone source changed while it was cloned")

// CloneSnapshot makes the folder at dst, which holds no project content, hold
// snapshotID. It writes the copy MaterializeSnapshot would make, but takes each
// plain file from source by cloning it instead of copying its bytes. source is
// the folder the record describes, and it must provably hold the snapshot
// before and after: the record lets that proof read no file. Links and files
// that are not plain are written from their verified blobs.
//
// It reports false, adding nothing to dst, when dst cannot hold clones of
// source or source does not hold the snapshot; the caller then copies with
// MaterializeSnapshot. It returns ErrCloneSourceChanged when source changed
// during the clone.
func (s *Store) CloneSnapshot(ctx context.Context, snapshotID, source string, record FileRecord, dst string) (bool, error) {
	if s == nil || s.db == nil || strings.TrimSpace(snapshotID) == "" {
		return false, fmt.Errorf("runtime fs store and snapshot are required for cloning")
	}
	sourceRoot, err := securefs.OpenRoot(source)
	if err != nil {
		return false, fmt.Errorf("open clone source: %w", err)
	}
	defer sourceRoot.Close()
	root, err := securefs.OpenRoot(dst)
	if err != nil {
		return false, fmt.Errorf("open private workspace: %w", err)
	}
	defer root.Close()
	if err := trackedfs.VisitTrackedEntriesRoot(ctx, root, func(entry trackedfs.TrackedEntry) error {
		return fmt.Errorf("a snapshot clone requires a private workspace without project content, found %q", entry.RelativePath)
	}); err != nil {
		return false, err
	}
	if !sourceRoot.CanCloneInto(root) {
		return false, nil
	}
	holds := func() (bool, error) {
		changes, err := s.CountChangesAgainstSnapshot(ctx, source, snapshotID, record)
		return changes == 0, err
	}
	if proven, err := holds(); err != nil || !proven {
		return false, err
	}
	blobs, err := s.openBlobReader()
	if err != nil {
		return false, err
	}
	defer blobs.Close()
	sources := newFolderCursor(sourceRoot)
	defer sources.Close()
	folders := newCreatingFolderCursor(root)
	defer folders.Close()
	err = s.VisitSnapshotManifest(ctx, snapshotID, func(entry SnapshotEntry) error {
		dir, name := folders.folder(entry.Path)
		if entry.EntryType == trackedfs.TypeFile && !strings.Contains(name, "/") {
			from, fromName := sources.folder(entry.Path)
			err := from.CloneInto(fromName, dir)
			if !errors.Is(err, securefs.ErrNotPlain) {
				return err
			}
		}
		if err := writeSnapshotEntry(ctx, blobs, entry, dir, name, dir.MaterializeRegularFrom); err != nil {
			return fmt.Errorf("copy private entry %q: %w", entry.Path, err)
		}
		return nil
	})
	if err != nil {
		return false, fmt.Errorf("clone snapshot %q: %w", snapshotID, err)
	}
	proven, err := holds()
	if err != nil {
		return false, err
	}
	if !proven {
		return false, ErrCloneSourceChanged
	}
	return true, nil
}
