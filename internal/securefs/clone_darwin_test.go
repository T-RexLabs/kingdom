package securefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestCloneIntoClonesAPlainFile(t *testing.T) {
	t.Parallel()
	sourcePath, targetPath := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(sourcePath, "tool.sh"), []byte("echo saved\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	// A copy written from the bytes has only the permissions, so the clone
	// drops the sticky bit.
	if err := os.Chmod(filepath.Join(sourcePath, "tool.sh"), 0o750|os.ModeSticky); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(sourcePath, "tool.sh"), modified, modified); err != nil {
		t.Fatal(err)
	}
	source, target := openTestRoot(t, sourcePath), openTestRoot(t, targetPath)
	if !source.CanCloneInto(target) {
		t.Fatal("CanCloneInto = false for two folders on the test volume")
	}
	if entries, _ := os.ReadDir(targetPath); len(entries) != 0 {
		t.Fatalf("CanCloneInto left %v behind", entries)
	}
	identity, err := source.CloneInto("tool.sh", target)
	if err != nil {
		t.Fatal(err)
	}
	if entry, err := source.ReadEntry("tool.sh"); err != nil || entry.Identity != identity {
		t.Fatalf("CloneInto returned identity %+v, the source has %+v (%v)", identity, entry.Identity, err)
	}
	info, err := os.Lstat(filepath.Join(targetPath, "tool.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != 0o750 || !info.ModTime().Equal(modified) {
		t.Fatalf("clone has mode %v and time %v", info.Mode(), info.ModTime())
	}
	if err := os.WriteFile(filepath.Join(targetPath, "tool.sh"), []byte("changed in the copy\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(sourcePath, "tool.sh")); string(data) != "echo saved\n" {
		t.Fatalf("writing the clone changed the source to %q", data)
	}
}

// Anything clonefile(2) would not copy as plain bytes is refused, and nothing
// is made: links, folders, special files, and files with flags or attributes.
func TestCloneIntoRefusesWhatIsNotAPlainFile(t *testing.T) {
	t.Parallel()
	sourcePath, targetPath := t.TempDir(), t.TempDir()
	write := func(name string) string {
		path := filepath.Join(sourcePath, name)
		if err := os.WriteFile(path, []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
		return path
	}
	if err := os.Symlink("../outside", filepath.Join(sourcePath, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(sourcePath, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(sourcePath, "pipe"), 0o644); err != nil {
		t.Fatal(err)
	}
	flagged := write("flagged")
	if err := unix.Chflags(flagged, unix.UF_IMMUTABLE); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Chflags(flagged, 0) })
	if err := unix.Setxattr(write("attributed"), "user.note", []byte("builder data"), 0); err != nil {
		t.Fatal(err)
	}
	source, target := openTestRoot(t, sourcePath), openTestRoot(t, targetPath)
	for _, name := range []string{"link", "dir", "pipe", "flagged", "attributed"} {
		if _, err := source.CloneInto(name, target); !errors.Is(err, ErrNotPlain) {
			t.Errorf("CloneInto(%q) = %v, want ErrNotPlain", name, err)
		}
	}
	for _, name := range []string{"dir/file", "../file", "", "/etc/hosts"} {
		if _, err := source.CloneInto(name, target); err == nil {
			t.Errorf("CloneInto(%q) succeeded", name)
		}
	}
	if entries, _ := os.ReadDir(targetPath); len(entries) != 0 {
		t.Fatalf("refused clones left %v behind", entries)
	}
}

func openTestRoot(t *testing.T, path string) *Root {
	t.Helper()
	root, err := OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = root.Close() })
	return root
}
