//go:build darwin || linux

package runtimefs

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"golang.org/x/sys/unix"

	"kingdom/internal/securefs"
	"kingdom/internal/trackedfs"
)

// newCloneFixture is a run folder as a builder leaves it: the saved files, a
// link and a script, beside content no snapshot holds. Everything is recorded
// as snapshot "built".
func newCloneFixture(t *testing.T) *recordFixture {
	t.Helper()
	f := newRecordFixture(t)
	writeTestFile(t, f.folder, "run.sh", "echo built\n")
	if err := os.Chmod(filepath.Join(f.folder, "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../a.txt", filepath.Join(f.folder, "dir", "link")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"node_modules/pkg/index.js", ".kingdom/state/secret", ".opencode/session", "dir/__pycache__/b.pyc"} {
		writeTestFile(t, f.folder, path, "not project content")
	}
	if err := unix.Mkfifo(filepath.Join(f.folder, "dir", "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.recordAll("built")
	return f
}

func TestCloneSnapshotCopiesExactlyTheSnapshotWithoutReadingIt(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t)
	var read []string
	f.store.digest = func(ctx context.Context, dir *securefs.Root, name, path, entryType string) (string, trackedfs.Metadata, securefs.FileIdentity, error) {
		read = append(read, path)
		return digestTracked(ctx, dir, name, path, entryType)
	}
	copyPath := t.TempDir()
	cloned, err := f.store.CloneSnapshot(context.Background(), "built", f.folder, f.record, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := runtime.GOOS == "darwin"; cloned != want {
		t.Fatalf("cloned = %v, want %v on %s", cloned, want, runtime.GOOS)
	}
	if !cloned {
		requireEmptyFolder(t, copyPath)
		return
	}
	if len(read) != 0 {
		t.Fatalf("clone read %v; the record proves every clone", read)
	}
	if changes, err := f.store.CountChangesAgainstSnapshot(context.Background(), copyPath, "built", FileRecord{}); err != nil || changes != 0 {
		t.Fatalf("copy differs from the snapshot in %d entries: %v", changes, err)
	}
	for _, path := range []string{"node_modules", ".kingdom", ".opencode", "dir/__pycache__", "dir/pipe"} {
		if _, err := os.Lstat(filepath.Join(copyPath, filepath.FromSlash(path))); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("copy holds %s, which no snapshot holds (%v)", path, err)
		}
	}
	if link, err := os.Readlink(filepath.Join(copyPath, "dir", "link")); err != nil || link != "../a.txt" {
		t.Fatalf("copied link = %q, %v", link, err)
	}
	if info, err := os.Stat(filepath.Join(copyPath, "run.sh")); err != nil || info.Mode().Perm() != 0o755 {
		t.Fatalf("copied script mode = %v, %v", info.Mode(), err)
	}
}

// A file changed after it was recorded is not what the record vouches for, so
// the copy takes it from its blob, and the copy is still the snapshot.
func TestCloneSnapshotWritesAChangedFileFromItsBlob(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t)
	path := filepath.Join(f.folder, "a.txt")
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
	copyPath := t.TempDir()
	cloned, err := f.store.CloneSnapshot(context.Background(), "built", f.folder, f.record, copyPath)
	if err != nil {
		t.Fatal(err)
	}
	if want := runtime.GOOS == "darwin"; cloned != want {
		t.Fatalf("cloned = %v, want %v on %s", cloned, want, runtime.GOOS)
	}
	if !cloned {
		requireEmptyFolder(t, copyPath)
		return
	}
	if data, err := os.ReadFile(filepath.Join(copyPath, "a.txt")); err != nil || string(data) != "saved" {
		t.Fatalf("copied a.txt = %q, %v; want the saved content", data, err)
	}
	if changes, err := f.store.CountChangesAgainstSnapshot(context.Background(), copyPath, "built", FileRecord{}); err != nil || changes != 0 {
		t.Fatalf("copy differs from the snapshot in %d entries: %v", changes, err)
	}
}

func TestCloneSnapshotNeedsTheRecord(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t)
	copyPath := t.TempDir()
	if cloned, err := f.store.CloneSnapshot(context.Background(), "built", f.folder, FileRecord{}, copyPath); err != nil || cloned {
		t.Fatalf("cloned = %v, %v without a record", cloned, err)
	}
	requireEmptyFolder(t, copyPath)
}

func TestCloneSnapshotRequiresAnEmptyCopy(t *testing.T) {
	t.Parallel()
	f := newCloneFixture(t)
	copyPath := t.TempDir()
	writeTestFile(t, copyPath, "left.txt", "left over")
	if cloned, err := f.store.CloneSnapshot(context.Background(), "built", f.folder, f.record, copyPath); err == nil || cloned {
		t.Fatalf("cloned = %v, %v; want an error", cloned, err)
	}
}

func requireEmptyFolder(t *testing.T, path string) {
	t.Helper()
	entries, err := os.ReadDir(path)
	if err != nil || len(entries) != 0 {
		t.Fatalf("copy folder holds %v, %v; want it untouched", entries, err)
	}
}

// As in a run: the folder was restored from a snapshot captured elsewhere, and
// the clone of each file must still be proven. The blob is damaged, so a file
// written from it would fail the copy.
func TestCloneSnapshotClonesAFolderRestoredFromTheSnapshot(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	saved := f.recordAll("recorded")
	blob, err := f.store.blobPath(saved["a.txt"].BlobID)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(blob, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(blob, []byte("DAMAGED"), 0o644); err != nil {
		t.Fatal(err)
	}
	copyPath := t.TempDir()
	cloned, err := f.store.CloneSnapshot(context.Background(), "saved", f.folder, f.record, copyPath)
	if want := runtime.GOOS == "darwin"; cloned != want || (want && err != nil) {
		t.Fatalf("cloned = %v, %v; want %v on %s", cloned, err, want, runtime.GOOS)
	}
	if !cloned {
		return
	}
	if data, err := os.ReadFile(filepath.Join(copyPath, "a.txt")); err != nil || string(data) != "saved" {
		t.Fatalf("copied a.txt = %q, %v", data, err)
	}
}
