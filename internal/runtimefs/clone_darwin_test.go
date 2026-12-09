package runtimefs

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/unix"
)

// A clone holds what MaterializeSnapshot writes: data, mode and time. The
// attributes and flags a builder may set are not snapshot content, and a flag
// like uchg would keep the copy from ever being removed.
func TestCloneSnapshotLeavesOutAttributesAndFlags(t *testing.T) {
	t.Parallel()
	f := newRecordFixture(t)
	path := filepath.Join(f.folder, "a.txt")
	if err := unix.Setxattr(path, "user.note", []byte("builder data"), 0); err != nil {
		t.Fatal(err)
	}
	if err := unix.Chflags(path, unix.UF_IMMUTABLE|unix.UF_HIDDEN); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Chflags(path, 0) })
	f.recordAll("flagged")
	copyPath := t.TempDir()
	cloned, err := f.store.CloneSnapshot(context.Background(), "flagged", f.folder, f.record, copyPath)
	if err != nil || !cloned {
		t.Fatalf("cloned = %v, %v", cloned, err)
	}
	clone := filepath.Join(copyPath, "a.txt")
	if size, err := unix.Listxattr(clone, nil); err != nil || size != 0 {
		t.Fatalf("clone keeps %d bytes of attribute names, %v", size, err)
	}
	var stat unix.Stat_t
	if err := unix.Lstat(clone, &stat); err != nil {
		t.Fatal(err)
	}
	if stat.Flags != 0 {
		t.Fatalf("clone keeps flags %#x", stat.Flags)
	}
	if err := os.Remove(clone); err != nil {
		t.Fatalf("the copy cannot be removed: %v", err)
	}
}
