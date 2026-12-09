package runtimefs

import (
	"context"
	"fmt"
	"strings"
	"time"

	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

// CloneSnapshot makes the folder at dst, which holds no project content, hold
// snapshotID: the copy MaterializeSnapshot would make. Each file the snapshot
// holds is cloned from the same path in source, the folder the record
// describes, and the clone is kept only if the file's identity once cloned is
// the recorded one, and the record says that identity holds the entry's
// content, mode and time. Any other file, and every link, is written from its
// verified blob. The record is valid only while no program of the run is
// running, and the caller guarantees that.
//
// It reports false, adding nothing to dst, when dst cannot hold clones of
// source or source keeps no usable record; the caller then copies with
// MaterializeSnapshot.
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
	files := openFileRecord(ctx, record, sourceRoot, false)
	defer files.Close()
	if files == nil || files.lookup == nil {
		return false, nil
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
			cloned, err := cloneRecordedFile(ctx, files, sources, entry, dir, name)
			if err != nil || cloned {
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
	return true, nil
}

// cloneRecordedFile clones entry from the source into dir as name, and keeps
// the clone only if it provably holds the entry. A file that cannot be cloned
// or proven is left for its blob.
func cloneRecordedFile(ctx context.Context, files *fileRecordSession, sources *folderCursor, entry SnapshotEntry, dir *securefs.Root, name string) (bool, error) {
	from, fromName := sources.folder(entry.Path)
	if strings.Contains(fromName, "/") {
		return false, nil
	}
	identity, err := from.CloneInto(fromName, dir)
	if err != nil {
		return false, nil
	}
	recorded, ok := files.content(ctx, entry.Path, identity)
	modified := identity.ModTimeSeconds*int64(time.Second) + identity.ModTimeNanoseconds
	if ok && recorded.BlobID == entry.BlobID && recorded.ModeBits == entry.ModeBits && modified == entry.ModifiedNS {
		return true, nil
	}
	if err := dir.RemoveEntry(name); err != nil {
		return false, fmt.Errorf("remove unproven clone of %q: %w", entry.Path, err)
	}
	return false, nil
}
