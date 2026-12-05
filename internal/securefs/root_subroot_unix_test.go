//go:build darwin || linux

package securefs

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestCreatedSubRootSyncsEachDirectoryEntryOnce(t *testing.T) {
	t.Parallel()
	root, err := OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	syncs := 0
	count := func(fd int) error { syncs++; return unix.Fsync(fd) }
	for round, want := range []int{2, 0} {
		syncs = 0
		sub, err := openSubRoot(root, "a/b", true, 0o755, count)
		if err != nil {
			t.Fatal(err)
		}
		sub.Close()
		if syncs != want {
			t.Fatalf("round %d: syncs=%d, want %d", round, syncs, want)
		}
	}
	syncs = 0
	sub, err := openSubRoot(root, "a/b/c", true, 0o755, nil)
	if err != nil {
		t.Fatal(err)
	}
	sub.Close()
	if syncs != 0 {
		t.Fatalf("a rebuildable sub-root synced %d times", syncs)
	}
}
