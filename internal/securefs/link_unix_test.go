//go:build darwin || linux

package securefs

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceLinkStoresItsTargetUnchanged(t *testing.T) {
	directory, outside := t.TempDir(), t.TempDir()
	guard := filepath.Join(outside, "guard.txt")
	if err := os.WriteFile(guard, []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	// Every target replaces the link before it, so nothing may follow that one.
	for _, target := range []string{guard, outside, "missing", "../../a//b/", "nested", " spaced ", strings.Repeat("x", 1000)} {
		if err := root.ReplaceLink("nested/link", target, 0o755); err != nil {
			t.Fatal(err)
		}
		if got, err := root.ReadLink("nested/link"); err != nil || got != target {
			t.Fatalf("link=%q err=%v, want %q", got, err, target)
		}
		if got, err := os.Readlink(filepath.Join(directory, "nested", "link")); err != nil || got != target {
			t.Fatalf("stored link=%q err=%v, want %q", got, err, target)
		}
	}
	if raw, err := os.ReadFile(guard); err != nil || string(raw) != "outside" {
		t.Fatalf("a link target changed: %q %v", raw, err)
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 1 {
		t.Fatalf("staged links are left: %v %v", entries, err)
	}
}

func TestReplaceLinkDoesNotFollowItsParents(t *testing.T) {
	directory, outside := t.TempDir(), t.TempDir()
	if err := os.Symlink(outside, filepath.Join(directory, "parent")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("secret", filepath.Join(outside, "link")); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if target, err := root.ReadLink("parent/link"); err == nil {
		t.Fatalf("read %q through a linked parent", target)
	}
	if err := root.ReplaceLink("parent/link", "own", 0o755); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(outside, "link")); err != nil || target != "secret" {
		t.Fatalf("outside link=%q err=%v", target, err)
	}
	if info, err := os.Lstat(filepath.Join(directory, "parent")); err != nil || !info.IsDir() {
		t.Fatalf("parent=%v err=%v, want a real directory", info, err)
	}
}

func TestReplaceLinkKeepsADirectory(t *testing.T) {
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "folder"), 0o755); err != nil {
		t.Fatal(err)
	}
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := root.ReplaceLink("folder", "target", 0o755); err == nil {
		t.Fatal("a link replaced a directory")
	}
	if entries, err := os.ReadDir(directory); err != nil || len(entries) != 1 || !entries[0].IsDir() {
		t.Fatalf("the directory or a staged link: %v %v", entries, err)
	}
	if _, err := root.ReadLink("folder"); err == nil {
		t.Fatal("read a directory as a link")
	}
}

func TestReplaceLinkNeverLeavesAGap(t *testing.T) {
	directory := t.TempDir()
	root, err := OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	link := filepath.Join(directory, "link")
	if err := os.Symlink("first", link); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		for range 500 {
			if err := root.ReplaceLink("link", "next", 0o755); err != nil {
				done <- err
				return
			}
		}
		done <- nil
	}()
	for {
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
			return
		default:
			if _, err := os.Lstat(link); err != nil {
				<-done
				t.Fatalf("the link was missing while it was replaced: %v", err)
			}
		}
	}
}
