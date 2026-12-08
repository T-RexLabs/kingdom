package securefs

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCloneIntoClonesFilesAndLinksWithoutFollowing(t *testing.T) {
	t.Parallel()
	sourcePath, targetPath := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(sourcePath, "tool.sh"), []byte("echo saved\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	modified := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	if err := os.Chtimes(filepath.Join(sourcePath, "tool.sh"), modified, modified); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../outside", filepath.Join(sourcePath, "link")); err != nil {
		t.Fatal(err)
	}
	source, target := openTestRoot(t, sourcePath), openTestRoot(t, targetPath)
	if !source.CanCloneInto(target) {
		t.Fatal("CanCloneInto = false for two folders on the test volume")
	}
	if entries, _ := os.ReadDir(targetPath); len(entries) != 0 {
		t.Fatalf("CanCloneInto left %v behind", entries)
	}
	for _, name := range []string{"tool.sh", "link"} {
		if err := source.CloneInto(name, target); err != nil {
			t.Fatalf("CloneInto(%q): %v", name, err)
		}
	}
	info, err := os.Lstat(filepath.Join(targetPath, "tool.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o750 || !info.ModTime().Equal(modified) {
		t.Fatalf("clone has mode %v and time %v", info.Mode(), info.ModTime())
	}
	if err := os.WriteFile(filepath.Join(targetPath, "tool.sh"), []byte("changed in the copy\n"), 0o750); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(sourcePath, "tool.sh")); string(data) != "echo saved\n" {
		t.Fatalf("writing the clone changed the source to %q", data)
	}
	if link, err := os.Readlink(filepath.Join(targetPath, "link")); err != nil || link != "../outside" {
		t.Fatalf("cloned link = %q, %v", link, err)
	}
}

func TestCloneIntoRefusesPathsAndFolders(t *testing.T) {
	t.Parallel()
	sourcePath := t.TempDir()
	if err := os.MkdirAll(filepath.Join(sourcePath, "dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourcePath, "dir", "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	source, target := openTestRoot(t, sourcePath), openTestRoot(t, t.TempDir())
	for _, name := range []string{"dir", "dir/file", "../file", "", "/etc/hosts"} {
		if err := source.CloneInto(name, target); err == nil {
			t.Errorf("CloneInto(%q) succeeded", name)
		}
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
