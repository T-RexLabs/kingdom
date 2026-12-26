package processguardian

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sync"
	"testing"
)

// testHomes is the folder for the run homes of the project whose guardian
// runtime is runtimeRoot.
func testHomes(t *testing.T, runtimeRoot string) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	homes, err := ProjectRunHomes(runtimeRoot, filepath.Join(root, "homes"))
	if err != nil {
		t.Fatal(err)
	}
	return homes
}

func runEnded(context.Context) (bool, error) { return true, nil }

func TestRunHomeIsSharedByTheRunsRequestsOnly(t *testing.T) {
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	first, err := HoldRunHome(runtimeRoot, homes, "run-a", "request-1", nil)
	if err != nil {
		t.Fatal(err)
	}
	second, err := HoldRunHome(runtimeRoot, homes, "run-a", "request-2", nil)
	if err != nil {
		t.Fatal(err)
	}
	other, err := HoldRunHome(runtimeRoot, homes, "run-b", "request-3", nil)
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
	t.Setenv("TMPDIR", t.TempDir())
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request", nil)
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
	if err := ReleaseRunHome(t.Context(), runtimeRoot, "run", runEnded); err != nil {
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
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ReleaseStaleShellScratch(t.Context(), runtimeRoot); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, true)
	again, err := HoldRunHome(runtimeRoot, homes, "run", "next-request", nil)
	if err != nil || again != home {
		t.Fatalf("the run's next request got %s (%v), want %s", again, err, home)
	}
}

func TestRunHomeThatVanishedIsReplaced(t *testing.T) {
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(home); err != nil {
		t.Fatal(err)
	}
	replacement, err := HoldRunHome(runtimeRoot, homes, "run", "next-request", nil)
	if err != nil {
		t.Fatal(err)
	}
	requireScratch(t, replacement, true)
}

// Go marks its module cache read-only: folders 0555, files 0444.
func TestRunHomeWithReadOnlyCachesIsRemoved(t *testing.T) {
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	module := filepath.Join(home, "go", "pkg", "mod", "golang.org", "x", "text@v0.21.0")
	if err := os.MkdirAll(module, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(module, "go.mod"), []byte("module golang.org/x/text\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	for dir := module; dir != filepath.Join(home, "go"); dir = filepath.Dir(dir) {
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "kept"), []byte("host"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(home, "outside")); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	if err := ReleaseRunHome(t.Context(), runtimeRoot, "run", runEnded); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, false)
	if _, err := os.Stat(filepath.Join(outside, "kept")); err != nil {
		t.Fatalf("removal followed a link out of the home: %v", err)
	}
}

func TestParallelRequestsOfOneRunShareOneHome(t *testing.T) {
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	paths := make([]string, 8)
	var wait sync.WaitGroup
	for i := range paths {
		wait.Go(func() {
			path, err := HoldRunHome(runtimeRoot, homes, "run", fmt.Sprintf("request-%d", i), nil)
			if err != nil {
				t.Error(err)
			}
			paths[i] = path
		})
	}
	wait.Wait()
	if len(slices.Compact(slices.Clone(paths))) != 1 {
		t.Fatalf("parallel requests of one run got different homes: %v", paths)
	}
	created, err := filepath.Glob(filepath.Join(homes, runHomePrefix+"*"))
	if err != nil || len(created) != 1 {
		t.Fatalf("homes folder holds %v (%v), want one home", created, err)
	}
}

func TestRunHomeOfARunThatIsLiveAgainIsKept(t *testing.T) {
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	home, err := HoldRunHome(runtimeRoot, homes, "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ReleaseShellScratch(t.Context(), runtimeRoot, "request"); err != nil {
		t.Fatal(err)
	}
	live := func(context.Context) (bool, error) { return false, nil }
	if err := ReleaseRunHome(t.Context(), runtimeRoot, "run", live); err != nil {
		t.Fatal(err)
	}
	requireScratch(t, home, true)
	if again, err := HoldRunHome(runtimeRoot, homes, "run", "next", nil); err != nil || again != home {
		t.Fatalf("the live run's next request got %s (%v), want %s", again, err, home)
	}
}

func TestNewRunHomeIsPreparedOnce(t *testing.T) {
	runtimeRoot := t.TempDir()
	homes := testHomes(t, runtimeRoot)
	prepared := 0
	prepare := func(home string) error {
		prepared++
		return os.WriteFile(filepath.Join(home, "seeded"), nil, 0o600)
	}
	home, err := HoldRunHome(runtimeRoot, homes, "run", "first", prepare)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HoldRunHome(runtimeRoot, homes, "run", "second", prepare); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "seeded")); err != nil || prepared != 1 {
		t.Fatalf("prepared %d times, seed %v; want once, before the first request", prepared, err)
	}
	if _, err := HoldRunHome(runtimeRoot, homes, "failing", "request", func(string) error { return os.ErrPermission }); err == nil {
		t.Fatal("a home that could not be prepared was used")
	}
	kept, _ := filepath.Glob(filepath.Join(homes, runHomePrefix+"*"))
	if len(kept) != 1 {
		t.Fatalf("a home that could not be prepared was kept: %v", kept)
	}
}

func TestNewRunHomeProvidesItsFolders(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows homes provide AppData")
	}
	runtimeRoot := t.TempDir()
	home, err := HoldRunHome(runtimeRoot, testHomes(t, runtimeRoot), "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, folder := range sandboxHomeFolders {
		if info, err := os.Stat(filepath.Join(home, filepath.FromSlash(folder.leaf))); err != nil || !info.IsDir() {
			t.Errorf("%s is missing: %v", folder.leaf, err)
		}
	}
	if info, err := os.Stat(filepath.Join(home, ".runtime")); err != nil || info.Mode().Perm() != 0o700 {
		t.Errorf("the runtime folder must be private: %v %v", info, err)
	}
}
