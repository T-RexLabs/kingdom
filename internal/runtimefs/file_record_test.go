//go:build darwin || linux

package runtimefs

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/securefs"
	"kingdom/internal/testutil/testdb"
	"kingdom/internal/trackedfs"
)

type recordFixture struct {
	t      *testing.T
	store  *Store
	record FileRecord
	folder string
}

// newRecordFixture saves {"a.txt": "saved", "b.txt": "other"} as snapshot
// "saved" and restores it into the run's folder.
func newRecordFixture(t *testing.T) *recordFixture {
	t.Helper()
	db := testdb.Open(t)
	store, err := NewStore(db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	seedRuntimeFSRun(t, db, "run_record")
	source := t.TempDir()
	writeTestFile(t, source, "a.txt", "saved")
	writeTestFile(t, source, "dir/b.txt", "other")
	f := &recordFixture{t: t, store: store, record: store.RunFolderRecord("run_record"), folder: t.TempDir()}
	f.capture("saved", source, FileRecord{})
	if err := store.RestoreSnapshot(context.Background(), "saved", f.folder, f.record); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *recordFixture) capture(id, root string, record FileRecord) map[string]SnapshotEntry {
	f.t.Helper()
	if _, err := f.store.CaptureSnapshot(context.Background(), CaptureSnapshotRequest{SnapshotID: id, RunID: "run_record", SnapshotKind: "baseline", RootPath: root, CreatedAt: "2026-12-05T00:00:00Z", Record: record}); err != nil {
		f.t.Fatal(err)
	}
	manifest, err := readTestManifest(f.store, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return manifest
}

// settle waits past the clock tick of the last change, so that the next
// operation can record the folder's files.
func settle() { time.Sleep(30 * time.Millisecond) }

// recordAll records the folder's files as they are.
func (f *recordFixture) recordAll(id string) map[string]SnapshotEntry {
	f.t.Helper()
	settle()
	return f.capture(id, f.folder, f.record)
}

// lie records that path holds the content of blobID while keeping its current
// identity, as only a file that did not change since it was recorded would.
func (f *recordFixture) lie(path, blobID string) {
	f.t.Helper()
	settle()
	root, err := securefs.OpenRoot(f.folder)
	if err != nil {
		f.t.Fatal(err)
	}
	defer root.Close()
	entry, err := root.ReadEntry(path)
	if err != nil {
		f.t.Fatal(err)
	}
	session := f.store.openFileRecord(context.Background(), f.record, root, true)
	defer session.Close()
	session.note(context.Background(), path, entry.Identity, blobID, 0o644)
	session.commit()
}

func (f *recordFixture) read(path string) string {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.folder, filepath.FromSlash(path)))
	if err != nil {
		f.t.Fatal(err)
	}
	return string(data)
}

func TestFileRecordIsTrustedWhileTheIdentityIsUnchanged(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	saved := f.recordAll("recorded")
	f.lie("a.txt", saved["dir/b.txt"].BlobID)

	// Capture, change counting and restore all take the recorded content
	// without reading the file, which still holds "saved".
	if got := f.capture("lied", f.folder, f.record)["a.txt"].BlobID; got != saved["dir/b.txt"].BlobID {
		t.Fatalf("capture read the file instead of the record: %s", got)
	}
	f.lie("a.txt", saved["dir/b.txt"].BlobID)
	if changes, err := f.store.CountChangesAgainstSnapshot(context.Background(), f.folder, "saved", f.record); err != nil || changes != 1 {
		t.Fatalf("change count = %d, %v; want the recorded content to differ once", changes, err)
	}
	if err := f.store.RestoreSnapshot(context.Background(), "lied", f.folder, f.record); err != nil {
		t.Fatal(err)
	}
	if got := f.read("a.txt"); got != "saved" {
		t.Fatalf("restore rewrote a file its record says is right: %q", got)
	}
	// Without the record the file is read, and restored.
	if err := f.store.RestoreSnapshot(context.Background(), "lied", f.folder, FileRecord{}); err != nil {
		t.Fatal(err)
	}
	if got := f.read("a.txt"); got != "other" {
		t.Fatalf("restore without a record = %q, want other", got)
	}
}

func TestFileRecordNoticesEveryChange(t *testing.T) {
	t.Parallel()
	changes := map[string]func(t *testing.T, path string){
		"same size, time put back": func(t *testing.T, path string) {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("SAVED"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
		},
		"mode only": func(t *testing.T, path string) {
			if err := os.Chmod(path, 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"replaced by a new file": func(t *testing.T, path string) {
			info, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			next := path + ".next"
			if err := os.WriteFile(next, []byte("SAVED"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(next, info.ModTime(), info.ModTime()); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(next, path); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newRecordFixture(t)
			f.recordAll("recorded")
			change(t, filepath.Join(f.folder, "a.txt"))
			if n, err := f.store.CountChangesAgainstSnapshot(context.Background(), f.folder, "saved", f.record); err != nil || n != 1 {
				t.Fatalf("change count = %d, %v; want 1", n, err)
			}
			if err := f.store.RestoreSnapshot(context.Background(), "saved", f.folder, f.record); err != nil {
				t.Fatal(err)
			}
			info, err := os.Stat(filepath.Join(f.folder, "a.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if got := f.read("a.txt"); got != "saved" || info.Mode().Perm() != 0o644 {
				t.Fatalf("after restore a.txt = %q %v", got, info.Mode().Perm())
			}
		})
	}
}

func TestFileRecordLeavesOutFilesChangedInTheTickItStarted(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	root, err := securefs.OpenRoot(f.folder)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	session := f.store.openFileRecord(context.Background(), f.record, root, true)
	defer session.Close()
	// Written after the record was stamped, so its change time is not older.
	writeTestFile(t, f.folder, "late.txt", "late")
	late, err := root.ReadEntry("late.txt")
	if err != nil {
		t.Fatal(err)
	}
	same := late.Identity
	same.ChangeTimeSeconds, same.ChangeTimeNanoseconds = session.observedFrom.ChangeTimeSeconds, session.observedFrom.ChangeTimeNanoseconds
	for _, identity := range []securefs.FileIdentity{late.Identity, same} {
		session.note(context.Background(), "late.txt", identity, strings.Repeat("0", 64), 0o644)
	}
	session.commit()
	reader := f.store.openFileRecord(context.Background(), f.record, root, false)
	defer reader.Close()
	for _, identity := range []securefs.FileIdentity{late.Identity, same} {
		if _, ok := reader.content(context.Background(), "late.txt", identity); ok {
			t.Fatalf("a file changed in the record's own tick was recorded: %+v", identity)
		}
	}
}

// countReads counts the files the store reads from here on.
func (f *recordFixture) countReads() *int {
	reads := new(int)
	f.store.digest = func(ctx context.Context, dir *securefs.Root, name, path, entryType string) (string, trackedfs.Metadata, securefs.FileIdentity, error) {
		*reads++
		return digestTracked(ctx, dir, name, path, entryType)
	}
	return reads
}

func TestFileRecordIsKeptByRestoreAndCapture(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	reads := f.countReads()
	expect := func(step string, want int, run func()) {
		t.Helper()
		*reads = 0
		run()
		if *reads != want {
			t.Fatalf("%s read %d files, want %d", step, *reads, want)
		}
	}
	restore := func() {
		if err := f.store.RestoreSnapshot(context.Background(), "saved", f.folder, f.record); err != nil {
			t.Fatal(err)
		}
	}
	settle()
	// The fill wrote both files, after its own stamp, so they are read once.
	expect("first capture", 2, func() { f.capture("first", f.folder, f.record) })
	expect("capture after a capture", 0, func() { f.capture("second", f.folder, f.record) })
	expect("restore after a capture", 0, restore)
	writeTestFile(t, f.folder, "a.txt", "SAVED")
	settle()
	expect("restore of a changed file", 1, restore)
	if got := f.read("a.txt"); got != "saved" {
		t.Fatalf("a.txt = %q", got)
	}
	if err := os.WriteFile(f.record.path, []byte("not a record"), 0o644); err != nil {
		t.Fatal(err)
	}
	settle()
	expect("restore with a damaged record", 2, restore)
	expect("restore after a restore", 0, restore)
	expect("change count", 0, func() {
		if n, err := f.store.CountChangesAgainstSnapshot(context.Background(), f.folder, "saved", f.record); err != nil || n != 0 {
			t.Fatalf("change count = %d, %v", n, err)
		}
	})
}

func TestFileRecordFromAnotherBootIsIgnored(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	f.recordAll("recorded")
	db, err := openRecordDB(f.record.path, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE boot SET id = 'an earlier boot'`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	reads := f.countReads()
	f.capture("after", f.folder, f.record)
	if *reads != 2 {
		t.Fatalf("a record from another boot was used: %d reads", *reads)
	}
}

func TestFileRecordThatCannotBeReadOnlyCostsReading(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	f.recordAll("recorded")
	if err := os.WriteFile(f.record.path, []byte("not a record"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, f.folder, "a.txt", "SAVED")
	if err := f.store.RestoreSnapshot(context.Background(), "saved", f.folder, f.record); err != nil {
		t.Fatal(err)
	}
	if got := f.read("a.txt"); got != "saved" {
		t.Fatalf("a.txt = %q after restore with a damaged record", got)
	}
	// The restore replaced the damaged record with a readable one.
	f.recordAll("again")
	f.lie("dir/b.txt", f.capture("probe", f.folder, FileRecord{})["a.txt"].BlobID)
	if n, err := f.store.CountChangesAgainstSnapshot(context.Background(), f.folder, "saved", f.record); err != nil || n != 1 {
		t.Fatalf("the replaced record was not used: %d, %v", n, err)
	}
}

func TestFailedRestoreKeepsTheLastRecord(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	f.recordAll("recorded")
	before, err := os.ReadFile(f.record.path)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, f.folder, "a.txt", "SAVED")
	manifest, err := readTestManifest(f.store, "saved")
	if err != nil {
		t.Fatal(err)
	}
	blob, err := f.store.blobPath(manifest["a.txt"].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("bad!!"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := f.store.RestoreSnapshot(context.Background(), "saved", f.folder, f.record); err == nil {
		t.Fatal("restore from a damaged blob succeeded")
	}
	after, err := os.ReadFile(f.record.path)
	if err != nil || string(after) != string(before) {
		t.Fatalf("a failed restore changed the record: %v", err)
	}
	leftovers, err := filepath.Glob(filepath.Join(filepath.Dir(f.record.path), ".files-*"))
	if err != nil || len(leftovers) != 0 {
		t.Fatalf("a failed restore left %v", leftovers)
	}
}

func TestRemoveFileRecordForgetsTheFolder(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	f.recordAll("recorded")
	if err := f.store.RemoveFileRecord(f.record); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.record.path); !os.IsNotExist(err) {
		t.Fatalf("record still there: %v", err)
	}
	if err := f.store.RemoveFileRecord(f.record); err != nil {
		t.Fatalf("removing a missing record: %v", err)
	}
}
