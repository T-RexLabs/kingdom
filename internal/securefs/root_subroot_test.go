//go:build darwin || linux || windows

package securefs

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	for _, path := range []string{"", "..", "a/../.."} {
		if sub, err := root.CreateDirRoot(path, 0o755); err == nil {
			sub.Close()
			t.Errorf("CreateDirRoot(%q) succeeded", path)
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
	if sub, err := root.OpenDirRoot("link"); err == nil {
		sub.Close()
		t.Fatal("OpenDirRoot followed a link")
	}
	sub, err := root.CreateDirRoot("link/inner", 0o755)
	if err != nil {
		t.Fatalf("create through a link's place: %v", err)
	}
	sub.Close()
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
		t.Fatalf("link target changed: %v %v", entries, err)
	}
	info, err := os.Lstat(filepath.Join(rootPath, "link"))
	if err != nil || !info.IsDir() {
		t.Fatalf("link was not replaced by a directory: %v %v", info, err)
	}
}

func TestCreateDirRootReplacesAFileInTheWay(t *testing.T) {
	t.Parallel()
	for _, create := range []func(*Root, string) (*Root, error){
		func(r *Root, p string) (*Root, error) { return r.CreateDirRoot(p, 0o755) },
		func(r *Root, p string) (*Root, error) { return r.MaterializeDirRoot(p, 0o755) },
	} {
		rootPath := t.TempDir()
		if err := os.WriteFile(filepath.Join(rootPath, "a"), []byte("file in the way"), 0o644); err != nil {
			t.Fatal(err)
		}
		root, err := OpenRoot(rootPath)
		if err != nil {
			t.Fatal(err)
		}
		sub, err := create(root, "a/b/c")
		if err != nil {
			root.Close()
			t.Fatalf("create sub-root: %v", err)
		}
		if err := sub.ReplaceRegular("leaf.txt", []byte("written"), 0o644, 0o755, time.Unix(1_700_000_000, 0)); err != nil {
			t.Fatal(err)
		}
		sub.Close()
		again, err := create(root, "a/b/c")
		if err != nil {
			t.Fatalf("create existing sub-root: %v", err)
		}
		again.Close()
		root.Close()
		got, err := os.ReadFile(filepath.Join(rootPath, "a", "b", "c", "leaf.txt"))
		if err != nil || string(got) != "written" {
			t.Fatalf("leaf = %q, %v", got, err)
		}
	}
}

func skipWithoutSymlinkPrivilege(t *testing.T, err error) {
	t.Helper()
	if errors.Is(err, os.ErrPermission) || errors.Is(err, windowsPrivilegeNotHeld) {
		t.Skip("creating symlinks requires a privilege on Windows")
	}
}
