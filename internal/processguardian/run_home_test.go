package processguardian

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// testHomes is a folder for run homes.
func testHomes(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "homes")
}

func TestRunHomeIsSharedByTheRunsRequestsOnly(t *testing.T) {
	homes := testHomes(t)
	runtimeRoot := t.TempDir()
	first, err := HoldRunHome(runtimeRoot, homes, "run-a", "request-1")
	if err != nil {
		t.Fatal(err)
	}
	second, err := HoldRunHome(runtimeRoot, homes, "run-a", "request-2")
	if err != nil {
		t.Fatal(err)
	}
	other, err := HoldRunHome(runtimeRoot, homes, "run-b", "request-3")
	if err != nil {
		t.Fatal(err)
	}
	if first != second || first == other {
		t.Fatalf("homes: run-a %s and %s, run-b %s; want one home per run", first, second, other)
	}
	if filepath.Dir(first) != homes {
		t.Fatalf("run home %s is outside %s", first, homes)
	}
	if info, err := os.Stat(first); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("run home must be private to the user: %v %v", info, err)
	}
	owners, err := RunHomeOwners(runtimeRoot)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(owners)
	if !slices.Equal(owners, []string{"run-a", "run-b"}) {
		t.Fatalf("owners = %v", owners)
	}
}

func TestRunHomeLastsUntilTheRunAndEveryHolderRelease(t *testing.T) {
	homes := testHomes(t)
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request")
	if err != nil {
		t.Fatal(err)
	}
	scratch, err := CreateShellScratch(runtimeRoot, "request")
	if err != nil {
		t.Fatal(err)
	}
	if err := recordCommandScratch(runtimeRoot, "command", scratch, home); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "cache"), []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	// The run keeps its home for its next request.
	requireScratch(t, home, true)
	if err := ReleaseRunHome(t.Context(), runtimeRoot, "run"); err != nil {
		t.Fatal(err)
	}
	// A command not yet proven stopped keeps it after the run ends.
	requireScratch(t, home, true)
	if err := ReleaseCommandScratch(t.Context(), runtimeRoot, "command"); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, false)
	requireScratch(t, scratch, false)
	if owners, err := RunHomeOwners(runtimeRoot); err != nil || len(owners) != 0 {
		t.Fatalf("owners after release = %v, %v", owners, err)
	}
}

func TestRestartKeepsRunHomes(t *testing.T) {
	homes := testHomes(t)
	runtimeRoot := t.TempDir()
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request")
	if err != nil {
		t.Fatal(err)
	}
	if err := ReleaseStaleShellScratch(t.Context(), runtimeRoot); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, true)
	again, err := HoldRunHome(runtimeRoot, homes, "run", "next-request")
	if err != nil || again != home {
		t.Fatalf("the run's next request got %s (%v), want %s", again, err, home)
	}
}

func TestRunHomeThatVanishedIsReplaced(t *testing.T) {
	homes := testHomes(t)
	runtimeRoot := t.TempDir()
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	replacement, err := HoldRunHome(runtimeRoot, homes, "run", "next-request")
	if err != nil {
		t.Fatal(err)
	}
	requireScratch(t, replacement, true)
}
