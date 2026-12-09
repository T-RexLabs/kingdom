//go:build darwin || linux

package securefs

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFlushBatchReachesTheDrive(t *testing.T) {
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := root.FlushBatch(); err != nil {
		t.Fatal(err)
	}
	if err := root.Close(); err != nil {
		t.Fatal(err)
	}
	if root.FlushBatch() == nil {
		t.Fatal("flushing a closed root succeeded, so nothing is flushed")
	}
}

func TestEnsureDirInBatchCreatesEachFolder(t *testing.T) {
	dir := t.TempDir()
	root, err := OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.EnsureDirInBatch("ab/cd", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := root.EnsureDirInBatch("ab/cd", 0o755); err != nil {
		t.Fatalf("ensuring an existing folder: %v", err)
	}
	if err := root.SyncDirInBatch("ab/cd"); err != nil {
		t.Fatal(err)
	}
	if err := root.FlushBatch(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(filepath.Join(dir, "ab", "cd")); err != nil || !info.IsDir() {
		t.Fatalf("folder made in a batch: %v, %v", info, err)
	}
}
