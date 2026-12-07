package processguardian

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

func TestCommandScratchRecoveryUsesRecordedDirectory(t *testing.T) {
	runtimeRoot := t.TempDir()
	path, err := os.MkdirTemp(t.TempDir(), "kingdom-shell-")
	if err != nil {
		t.Fatal(err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	const guardID = "managed-shell-scratch-fixture"
	if err := recordCommandScratch(runtimeRoot, guardID, path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "output"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := RemoveCommandScratch(t.Context(), runtimeRoot, guardID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scratch directory survived recovery: %v", err)
	}
	if err := RemoveCommandScratch(t.Context(), runtimeRoot, guardID); err != nil {
		t.Fatalf("scratch cleanup retry: %v", err)
	}
}

func TestCommandScratchRecoveryLeavesReplacementUntouched(t *testing.T) {
	runtimeRoot := t.TempDir()
	path, err := os.MkdirTemp(t.TempDir(), "kingdom-shell-")
	if err != nil {
		t.Fatal(err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	const guardID = "managed-shell-replacement-fixture"
	if err := recordCommandScratch(runtimeRoot, guardID, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := RemoveCommandScratch(t.Context(), runtimeRoot, guardID); err == nil {
		t.Fatal("scratch cleanup accepted a different directory identity")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("replacement directory was removed: %v", err)
	}
}
