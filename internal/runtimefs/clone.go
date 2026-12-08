package runtimefs

import (
	"context"
	"fmt"
	"strings"

	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

// CloneSnapshot makes the folder at dst, which holds no project content, hold
// snapshotID by cloning the files and links of source, a folder whose record
// proves it holds that snapshot. Only what the snapshot holds is cloned, so the
// copy is the one MaterializeSnapshot would make, without reading or writing
// any content.
//
// It reports false, with dst untouched, when dst cannot hold clones of source
// or source does not hold the snapshot; the caller then copies with
// MaterializeSnapshot. The caller guarantees that nothing changes source until
// it returns.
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
	if err := requireNoTrackedContent(ctx, root); err != nil {
		return false, err
	}
	if !sourceRoot.CanCloneInto(root) {
		return false, nil
	}
	changes, err := s.CountChangesAgainstSnapshot(ctx, source, snapshotID, record)
	if err != nil || changes != 0 {
		return false, err
	}
	folders := newCreatingFolderCursor(root)
	defer folders.Close()
	err = trackedfs.VisitTrackedEntriesRoot(ctx, sourceRoot, func(entry trackedfs.TrackedEntry) error {
		entryType, err := trackedfs.RecordedType(sourceRoot, entry.RelativePath, entry.Type)
		if err != nil || entryType == "" {
			return err
		}
		dir, rest := folders.folder(entry.RelativePath)
		if rest != entry.Name {
			return fmt.Errorf("create private folder for %q", entry.RelativePath)
		}
		return entry.Dir.CloneInto(entry.Name, dir)
	})
	if err != nil {
		return false, fmt.Errorf("clone snapshot %q: %w", snapshotID, err)
	}
	return true, nil
}

// requireNoTrackedContent refuses a copy folder that holds anything a snapshot
// could hold. What no snapshot holds may be there, such as the .git of a
// private checkout.
func requireNoTrackedContent(ctx context.Context, root *securefs.Root) error {
	return trackedfs.VisitTrackedEntriesRoot(ctx, root, func(entry trackedfs.TrackedEntry) error {
		return fmt.Errorf("a snapshot copy requires a private workspace without project content, found %q", entry.RelativePath)
	})
}
