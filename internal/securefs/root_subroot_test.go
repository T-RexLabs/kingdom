//go:build darwin || linux || windows

package securefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenDirRootPinsAnExistingDirectory(t *testing.T) {
	t.Parallel()
	rootPath := t.TempDir()
	if err := os.MkdirAll(filepath.Join(rootPath, "a", "b"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootPath, "a", "b", "file.txt"), []byte("inside"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sub, err := root.OpenDirRoot("a/b")
	if err != nil {
		t.Fatalf("open sub-root: %v", err)
	}
	defer sub.Close()
	got, err := sub.ReadRegular("file.txt", 64)
	if err != nil || string(got) != "inside" {
		t.Fatalf("read through sub-root = %q, %v", got, err)
	}
	if want := filepath.Join(root.Name(), "a", "b"); sub.Name() != want {
		t.Fatalf("sub-root name = %q, want %q", sub.Name(), want)
	}
}

func TestOpenDirRootRefusesEscapesAndFiles(t *testing.T) {
	t.Parallel()
	rootPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(rootPath, "file"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, path := range []string{"", ".", "..", "a/../..", filepath.Join(rootPath, "file"), "file", "missing"} {
		if sub, err := root.OpenDirRoot(path); err == nil {
			sub.Close()
			t.Errorf("OpenDirRoot(%q) succeeded", path)
		}
	}
}

func TestOpenDirRootNeverFollowsALink(t *testing.T) {
	t.Parallel()
	rootPath, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(rootPath, "link")); err != nil {
		skipWithoutSymlinkPrivilege(t, err)
		t.Fatal(err)
	}
	root, err := OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := os.Mkdir(filepath.Join(outside, "inner"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"link", "link/inner"} {
		if sub, err := root.OpenDirRoot(path); err == nil {
			sub.Close()
			t.Errorf("OpenDirRoot(%q) followed a link", path)
		}
	}
}

func skipWithoutSymlinkPrivilege(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, os.ErrPermission) || errors.Is(err, windowsPrivilegeNotHeld) {
		t.Skip("creating symlinks requires a privilege on Windows")
	}
}
