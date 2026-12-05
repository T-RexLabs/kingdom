//go:build darwin || linux

package securefs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTouchIdentityStampsTheRootWithItsOwnClock(t *testing.T) {
	t.Parallel()
	path := t.TempDir()
	root, err := OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	changed := func(name string) FileIdentity {
		t.Helper()
		if err := os.WriteFile(filepath.Join(path, name), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		entry, err := root.ReadEntry(name)
		if err != nil {
			t.Fatal(err)
		}
		return entry.Identity
	}
	older := func(a, b FileIdentity) bool {
		return a.ChangeTimeSeconds < b.ChangeTimeSeconds || a.ChangeTimeSeconds == b.ChangeTimeSeconds && a.ChangeTimeNanoseconds < b.ChangeTimeNanoseconds
	}
	earlier := changed("earlier")
	time.Sleep(30 * time.Millisecond)
	stamp, err := root.TouchIdentity()
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(30 * time.Millisecond)
	later := changed("later")
	if !older(earlier, stamp) || !older(stamp, later) {
		t.Fatalf("stamp is not between the changes around it: %+v, %+v, %+v", earlier, stamp, later)
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 2 {
		t.Fatalf("touch left something behind: %v %v", entries, err)
	}
}
