package runtimefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/securefs"
	"kingdom/internal/testutil/testdb"
)

func TestCaptureSnapshotFlushesBlobsOnceBeforeMetadataCommit(t *testing.T) {
	db := testdb.Open(t)
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedRuntimeFSRun(t, db, "run_flush")
	root := t.TempDir()
	for _, name := range []string{"one", "two", "three"} {
		writeTestFile(t, root, name, name)
	}
	snapshots := func() (count int) {
		t.Helper()
		if err := db.QueryRow(`SELECT COUNT(1) FROM filesystem_snapshots`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		return count
	}
	errFlush := errors.New("injected flush failure")
	flushes := 0
	store.flushBatch = func(flushed *securefs.Root) error {
		flushes++
		blobs, err := filepath.Glob(filepath.Join(store.blobRoot, "*", "*", "*"))
		if err != nil || len(blobs) != 3 || snapshots() != 0 {
			t.Fatalf("flush saw %d blobs and %d snapshots, want 3 and 0: %v", len(blobs), snapshots(), err)
		}
		if flushes == 1 {
			return errFlush
		}
		return flushed.FlushBatch()
	}
	capture := func() error {
		_, err := store.CaptureSnapshot(context.Background(), CaptureSnapshotRequest{SnapshotID: "snap_flush", RunID: "run_flush", SnapshotKind: "baseline", RootPath: root, CreatedAt: "2026-03-01T12:00:00Z"})
		return err
	}
	if err := capture(); !errors.Is(err, errFlush) || snapshots() != 0 {
		t.Fatalf("capture error=%v with %d snapshots, want the flush failure and none", err, snapshots())
	}
	// Every blob is already stored now, but none of them was flushed.
	if err := capture(); err != nil || snapshots() != 1 || flushes != 2 {
		t.Fatalf("repeated capture error=%v snapshots=%d flushes=%d, want one snapshot after a second flush", err, snapshots(), flushes)
	}
}

func TestRestoreSnapshotFlushesOnceAfterItsLastChange(t *testing.T) {
	store, snapshotID := captureRestoreSecurityFixture(t, "run_restore_flush", "snap_restore_flush", "nested/file.txt")
	root := t.TempDir()
	writeTestFile(t, root, "extra.txt", "remove me")
	errFlush := errors.New("injected flush failure")
	flushes := 0
	store.flushBatch = func(*securefs.Root) error {
		flushes++
		assertTestFile(t, root, "nested/file.txt", "canonicalcanonical")
		if _, err := os.Lstat(filepath.Join(root, "extra.txt")); !os.IsNotExist(err) {
			t.Fatalf("flush came before the extra file was removed: %v", err)
		}
		return errFlush
	}
	if err := store.RestoreSnapshot(context.Background(), snapshotID, root, FileRecord{}); !errors.Is(err, errFlush) || flushes != 1 {
		t.Fatalf("restore error=%v flushes=%d, want one failed flush", err, flushes)
	}
}

func TestRecoverMissingSnapshotBlobsFlushesRecoveredBlobs(t *testing.T) {
	store, snapshotID := captureRestoreSecurityFixture(t, "run_recover_flush", "snap_recover_flush", "file.txt")
	source := t.TempDir()
	if err := store.RestoreSnapshot(context.Background(), snapshotID, source, FileRecord{}); err != nil {
		t.Fatal(err)
	}
	manifest, err := readTestManifest(store, snapshotID)
	if err != nil {
		t.Fatal(err)
	}
	blob, err := store.blobPath(manifest["file.txt"].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(blob); err != nil {
		t.Fatal(err)
	}
	errFlush := errors.New("injected flush failure")
	store.flushBatch = func(*securefs.Root) error {
		if _, err := os.Stat(blob); err != nil {
			t.Fatalf("flush came before the blob was recovered: %v", err)
		}
		return errFlush
	}
	if err := store.RecoverMissingSnapshotBlobs(context.Background(), snapshotID, source); !errors.Is(err, errFlush) {
		t.Fatalf("recovery error=%v, want the flush failure", err)
	}
}
