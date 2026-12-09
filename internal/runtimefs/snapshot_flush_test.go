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
	// The blobs of a batch that was not made durable may only be in memory, so
	// the failed capture removed them and the next one stores them again.
	if blobs, err := filepath.Glob(filepath.Join(store.blobRoot, "*", "*", "*")); err != nil || len(blobs) != 0 {
		t.Fatalf("a failed flush left %d blobs: %v", len(blobs), err)
	}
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
	// What a failed flush leaves may only be in memory, so a later restore must
	// write it again rather than find it in place.
	if _, err := os.Lstat(filepath.Join(root, "nested", "file.txt")); !os.IsNotExist(err) {
		t.Fatalf("a failed flush left the restored file: %v", err)
	}
}

func TestRecoverMissingSnapshotBlobsStoresEachBlobDurably(t *testing.T) {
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
	// A snapshot already holds the blob, so no crash may leave it unwritten
	// under its name: each recovered blob is durable before recovery goes on.
	store.flushBatch = func(*securefs.Root) error {
		t.Fatal("recovery flushed a batch instead of storing each blob durably")
		return nil
	}
	durableSyncs := 0
	store.syncBlobDir = func(blobID string, level blobDurability) error {
		if level != blobDurable {
			t.Fatalf("recovered blob %s synced as %v, want durable", blobID, level)
		}
		if _, err := os.Stat(blob); err != nil {
			t.Fatalf("blob directory synced before the blob was recovered: %v", err)
		}
		durableSyncs++
		return store.syncBlobDirectoryOnDisk(blobID, level)
	}
	if err := store.RecoverMissingSnapshotBlobs(context.Background(), snapshotID, source); err != nil || durableSyncs != 1 {
		t.Fatalf("recovery error=%v with %d durable blob directory syncs, want none and one", err, durableSyncs)
	}
}
