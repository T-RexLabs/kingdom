package securefs

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestRenameNoReplaceNeverTakesATakenName(t *testing.T) {
	dir := t.TempDir()
	from, to := filepath.Join(dir, "from"), filepath.Join(dir, "to")
	if err := os.WriteFile(from, []byte("new"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, []byte("held"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RenameNoReplace(from, to); !errors.Is(err, fs.ErrExist) {
		t.Fatalf("renaming onto a taken name: %v, want fs.ErrExist", err)
	}
	if held, err := os.ReadFile(to); err != nil || string(held) != "held" {
		t.Fatalf("the taken name holds %q, %v", held, err)
	}
	if err := os.Remove(to); err != nil {
		t.Fatal(err)
	}
	if err := RenameNoReplace(from, to); err != nil {
		t.Fatal(err)
	}
	if moved, err := os.ReadFile(to); err != nil || string(moved) != "new" {
		t.Fatalf("the free name holds %q, %v", moved, err)
	}
	if _, err := os.Lstat(from); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the old name is still there: %v", err)
	}
}
