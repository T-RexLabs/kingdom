package processguardian

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestWritableWorkspaceFoldersFindsOutermostNamedFolders(t *testing.T) {
	workspace := t.TempDir()
	for _, folder := range []string{"node_modules/pkg/node_modules", "web/Node_Modules", "web/src", ".git/node_modules", "linked"} {
		if err := os.MkdirAll(filepath.Join(workspace, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Join(outside, "node_modules"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(workspace, "linked", "outside")); err != nil {
		t.Fatal(err)
	}
	folders, err := writableWorkspaceFolders(workspace, []string{"node_modules", ".next"}, []string{filepath.Join(workspace, ".git")})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(workspace, "node_modules"), filepath.Join(workspace, "web", "Node_Modules")}
	if !slices.Equal(folders, want) {
		t.Fatalf("writable folders %q, want %q", folders, want)
	}
}
