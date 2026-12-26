package processguardian

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// testHomesRoot is a folder for every project's run homes.
func testHomesRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(root, "homes")
}

func projectHomes(t *testing.T, runtimeRoot, root string) string {
	t.Helper()
	group, err := ProjectRunHomes(runtimeRoot, root)
	if err != nil {
		t.Fatal(err)
	}
	return group
}

func sweep(t *testing.T, root string) {
	t.Helper()
	if err := SweepRunHomes(t.Context(), root); err != nil {
		t.Fatal(err)
	}
}

func requireEntries(t *testing.T, root string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if strings.Join(names, " ") != strings.Join(want, " ") {
		t.Fatalf("run homes folder holds %v, want %v", names, want)
	}
}

func TestProjectRunHomesAreOneFolderNamingTheProject(t *testing.T) {
	root := testHomesRoot(t)
	runtimeRoot, other := t.TempDir(), t.TempDir()
	group := projectHomes(t, runtimeRoot, root)
	if again := projectHomes(t, runtimeRoot, root); again != group {
		t.Fatalf("project homes moved from %s to %s across starts", group, again)
	}
	if projectHomes(t, other, root) == group {
		t.Fatal("two projects share one homes folder")
	}
	if owner, err := os.ReadFile(filepath.Join(group, "owner")); err != nil || strings.TrimSpace(string(owner)) != runtimeRoot {
		t.Fatalf("owner = %q, %v; want %s", owner, err, runtimeRoot)
	}
	if info, err := os.Stat(group); err != nil || info.Mode().Perm() != 0o700 {
		t.Fatalf("project homes must be private to the user: %v %v", info, err)
	}
}

func TestSweepRemovesTheHomesOfARemovedProjectOnly(t *testing.T) {
	root := testHomesRoot(t)
	removed, live := t.TempDir(), t.TempDir()
	removedHomes, liveHomes := projectHomes(t, removed, root), projectHomes(t, live, root)
	removedHome, err := HoldRunHome(removed, removedHomes, "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	liveHome, err := HoldRunHome(live, liveHomes, "run", "request", nil)
	if err != nil {
		t.Fatal(err)
	}
	// Go leaves its module cache read-only.
	cache := filepath.Join(removedHome, ".cache", "go-mod", "example.com")
	if err := os.MkdirAll(cache, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cache, "go.mod"), []byte("module example.com\n"), 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(cache, 0o555); err != nil {
		t.Fatal(err)
	}
	sweep(t, root)
	if _, err := os.Stat(removedHome); err != nil {
		t.Fatalf("a live project's home was removed: %v", err)
	}
	if err := os.RemoveAll(removed); err != nil {
		t.Fatal(err)
	}
	sweep(t, root)
	requireEntries(t, root, filepath.Base(liveHomes))
	if _, err := os.Stat(liveHome); err != nil {
		t.Fatalf("another project's home was removed: %v", err)
	}
}

func TestSweepRemovesTheHomesOfAProjectSetUpAgain(t *testing.T) {
	root := testHomesRoot(t)
	runtimeRoot := t.TempDir()
	old := projectHomes(t, runtimeRoot, root)
	if err := os.Remove(filepath.Join(runtimeRoot, "run-homes")); err != nil {
		t.Fatal(err)
	}
	current := projectHomes(t, runtimeRoot, root)
	if current == old {
		t.Fatal("a project set up again reused the old homes folder")
	}
	sweep(t, root)
	requireEntries(t, root, filepath.Base(current))
}

func TestSweepRemovesAProjectWhoseFolderBecameAFile(t *testing.T) {
	root := testHomesRoot(t)
	parent := t.TempDir()
	runtimeRoot := filepath.Join(parent, "runtime")
	if err := os.Mkdir(runtimeRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	projectHomes(t, runtimeRoot, root)
	if err := os.RemoveAll(runtimeRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(runtimeRoot, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	sweep(t, root)
	requireEntries(t, root)
}

// A moved project takes its homes over at its next start. If another Kingdom
// sweeps first, the old runtime root is gone and the homes go with it.
func TestMovedProjectTakesItsHomesOverAtStart(t *testing.T) {
	root := testHomesRoot(t)
	parent := t.TempDir()
	before, after := filepath.Join(parent, "before"), filepath.Join(parent, "after")
	if err := os.Mkdir(before, 0o700); err != nil {
		t.Fatal(err)
	}
	group := projectHomes(t, before, root)
	if err := os.Rename(before, after); err != nil {
		t.Fatal(err)
	}
	if moved := projectHomes(t, after, root); moved != group {
		t.Fatalf("moved project got %s, want its homes %s", moved, group)
	}
	sweep(t, root)
	requireEntries(t, root, filepath.Base(group))
}

func TestSweepKeepsWhatItCannotAttribute(t *testing.T) {
	root := testHomesRoot(t)
	// A group whose owner isn't written yet, a home from before groups, and a
	// stray file.
	for _, folder := range []string{"project-0123456789abcdef", "kingdom-home-42", "project-not-hex"} {
		if err := os.MkdirAll(filepath.Join(root, folder), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(root, "notes"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// A link that looks like a group of a removed project; its target stays.
	target := t.TempDir()
	if err := os.WriteFile(filepath.Join(target, "owner"), []byte(filepath.Join(t.TempDir(), "gone")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(target, filepath.Join(root, "project-fedcba9876543210")); err != nil {
			t.Fatal(err)
		}
	}
	before, _ := os.ReadDir(root)
	sweep(t, root)
	after, _ := os.ReadDir(root)
	if len(after) != len(before) {
		t.Fatalf("sweep removed what it cannot attribute: %v -> %v", before, after)
	}
	if _, err := os.Stat(filepath.Join(target, "owner")); err != nil {
		t.Fatalf("sweep followed a link: %v", err)
	}
}

func TestSweepFinishesARemovalCutShort(t *testing.T) {
	root := testHomesRoot(t)
	locked := filepath.Join(root, ".removing-0123456789abcdef", "home", "cache")
	if err := os.MkdirAll(locked, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(locked, "entry"), nil, 0o444); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(locked, 0o555); err != nil {
		t.Fatal(err)
	}
	sweep(t, root)
	requireEntries(t, root)
}

func TestSweepWithoutHomesFolderDoesNothing(t *testing.T) {
	sweep(t, testHomesRoot(t))
}

// A project creates its homes folder while other Kingdoms sweep: the pointer
// is written first, so no sweep ever sees an owner its project doesn't name.
func TestSweepNeverRemovesAProjectSettingUp(t *testing.T) {
	root := testHomesRoot(t)
	done := make(chan struct{})
	var sweeps sync.WaitGroup
	for range 2 {
		sweeps.Go(func() {
			for {
				select {
				case <-done:
					return
				default:
					if err := SweepRunHomes(t.Context(), root); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	var homes []string
	for range 40 {
		runtimeRoot := t.TempDir()
		home, err := HoldRunHome(runtimeRoot, projectHomes(t, runtimeRoot, root), "run", "request", nil)
		if err != nil {
			t.Fatal(err)
		}
		homes = append(homes, home)
	}
	close(done)
	sweeps.Wait()
	for _, home := range homes {
		if _, err := os.Stat(home); err != nil {
			t.Fatalf("a sweep removed the home of a project setting up: %v", err)
		}
	}
}

// A copy of a project, made with its Kingdom folder, carries the original's
// pointer; it gets homes of its own, so removing either never removes the
// other's.
func TestCopiedProjectGetsHomesOfItsOwn(t *testing.T) {
	root := testHomesRoot(t)
	original, copied := t.TempDir(), t.TempDir()
	originalHomes := projectHomes(t, original, root)
	pointer, err := os.ReadFile(filepath.Join(original, "run-homes"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(copied, "run-homes"), pointer, 0o600); err != nil {
		t.Fatal(err)
	}
	copiedHomes := projectHomes(t, copied, root)
	if copiedHomes == originalHomes {
		t.Fatal("a copied project shares the original's homes")
	}
	if again := projectHomes(t, original, root); again != originalHomes {
		t.Fatalf("the original lost its homes to the copy: %s", again)
	}
	if err := os.RemoveAll(original); err != nil {
		t.Fatal(err)
	}
	sweep(t, root)
	requireEntries(t, root, filepath.Base(copiedHomes))
}

func TestCancelledSweepStopsBeforeTheNextFolder(t *testing.T) {
	root := testHomesRoot(t)
	removed := t.TempDir()
	projectHomes(t, removed, root)
	if err := os.RemoveAll(removed); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := SweepRunHomes(ctx, root); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled sweep returned %v", err)
	}
	entries, _ := os.ReadDir(root)
	if len(entries) != 1 {
		t.Fatalf("a cancelled sweep removed %v", entries)
	}
}
