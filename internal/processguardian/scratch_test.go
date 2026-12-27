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
	if err := recordCommandScratch(runtimeRoot, guardID, path, testHome(t)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(path, "output"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, guardID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scratch directory survived recovery: %v", err)
	}
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, guardID); err != nil {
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
	if err := recordCommandScratch(runtimeRoot, guardID, path, testHome(t)); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, path+"-original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, guardID); err == nil {
		t.Fatal("scratch cleanup accepted a different directory identity")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("replacement directory was removed: %v", err)
	}
}

func requireScratch(t *testing.T, path string, exists bool) {
	t.Helper()
	_, err := os.Stat(path)
	if exists && err != nil {
		t.Fatalf("scratch directory was removed: %v", err)
	}
	if !exists && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("scratch directory survived its last release: %v", err)
	}
}

func TestShellScratchLastsUntilTheRequestAndItsCommandsRelease(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	path, err := CreateShellScratch(runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	for _, guardID := range []string{"first", "second"} {
		if err := recordCommandScratch(runtimeRoot, guardID, path, testHome(t)); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(path, "kept"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, "first"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, path, true)
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	// A command not yet proven stopped keeps the directory after its request.
	requireScratch(t, path, true)
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, "second"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, path, false)
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatalf("scratch release retry: %v", err)
	}
}

func TestShellScratchWithoutCommandsIsRemovedWithItsRequest(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	path, err := CreateShellScratch(runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := CreateShellScratch(runtimeRoot, "request"); err == nil {
		t.Fatal("a request was given a second scratch directory")
	}
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, path, false)
}

func TestRequestHomeStaysUntilItsCommandStops(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	scratch, err := CreateShellScratch(runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	home, err := CreateRequestHome(runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	if home == scratch {
		t.Fatal("request home must be separate from scratch")
	}
	if err := recordCommandScratch(runtimeRoot, "command", scratch, home); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, true)
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, "command"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, false)
}

func TestStaleShellScratchIsReleasedExceptWhatCommandsStillHold(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	idle, err := CreateShellScratch(runtimeRoot, "idle")
	if err != nil {
		t.Fatal(err)
	}
	busy, err := CreateShellScratch(runtimeRoot, "busy")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordCommandScratch(runtimeRoot, "unproven", busy, testHome(t)); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseStaleShellScratch(t.Context(), runtimeRoot); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, idle, false)
	requireScratch(t, busy, true)
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, "unproven"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, busy, false)
}

func TestShellScratchReleaseIgnoresFilesThatAreNotRecords(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	path, err := CreateShellScratch(runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordCommandScratch(runtimeRoot, "command", path, testHome(t)); err != nil {
		t.Fatal(err)
	}
	// A write that a crash interrupted leaves its staging file beside the records.
	for _, stray := range []string{commandScratchRecords + "/.kingdom-restore-0a1b", shellScratchHolds + "/notes.json"} {
		if err := os.WriteFile(filepath.Join(runtimeRoot, stray), []byte("{"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, path, true)
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, "command"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, path, false)
	if err := ReleaseStaleShellScratch(t.Context(), runtimeRoot); err != nil {
		t.Fatal(err)
	}
}

// testHome is a directory shaped like a run home, for records that need one.
func testHome(t *testing.T) string {
	t.Helper()
	path, err := os.MkdirTemp(t.TempDir(), runHomePrefix)
	if err != nil {
		t.Fatal(err)
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return path
}
