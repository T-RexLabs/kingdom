package securefs

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestRemoveEmptyDirTree(t *testing.T) {
	for _, test := range []struct {
		name, directory, file, path string
		empty                       bool
	}{
		{name: "nested empty directories", directory: "a/b/c", path: "a", empty: true},
		{name: "file deep inside", directory: "a/empty", file: "a/b/file", path: "a"},
		{name: "regular file", file: "a", path: "a"},
		{name: "file instead of a parent", file: "a", path: "a/b"},
		{name: "missing", path: "a/b"},
	} {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			if err := os.MkdirAll(filepath.Join(directory, filepath.FromSlash(test.directory)), 0o755); err != nil {
				t.Fatal(err)
			}
			if test.file != "" {
				file := filepath.Join(directory, filepath.FromSlash(test.file))
				if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(file, []byte("keep"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			root, err := OpenRoot(directory)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			if empty, err := root.IsEmptyDirTree(context.Background(), test.path); err != nil || empty != test.empty {
				t.Fatalf("empty=%t err=%v, want %t", empty, err, test.empty)
			}
			if err := root.RemoveEmptyDirTree(context.Background(), test.path); err != nil {
				t.Fatal(err)
			}
			if test.empty {
				if _, err := os.Lstat(filepath.Join(directory, test.path)); !os.IsNotExist(err) {
					t.Fatalf("empty directories remain: %v", err)
				}
				return
			}
			for _, kept := range []string{test.directory, test.file} {
				if _, err := os.Lstat(filepath.Join(directory, filepath.FromSlash(kept))); err != nil {
					t.Fatalf("%q was removed: %v", kept, err)
				}
			}
		})
	}
}
