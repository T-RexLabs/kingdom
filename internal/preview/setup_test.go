//go:build darwin || linux

package preview

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func setupDeclaration(command string) string {
	return serveDeclaration("serve", "  setup:\n    command: "+command+"\n    inputs: [package-lock.json]\n")
}

func (f *previewFixture) installs(t *testing.T) int {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(f.runs.folder, "node_modules", "installs.txt"))
	if os.IsNotExist(err) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return strings.Count(string(raw), "installed")
}

func (f *previewFixture) restart(t *testing.T) {
	t.Helper()
	if _, err := f.manager.Restart(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
}

// Setup runs before the first start, is skipped while its command and
// inputs are unchanged, runs again when a lockfile changes, and on Reinstall.
func TestSetupRunsWhenItsInputsChange(t *testing.T) {
	f := newPreviewFixture(t, setupDeclaration("./server install"))
	if err := os.WriteFile(filepath.Join(f.runs.folder, "package-lock.json"), []byte(`{"v":1}`), 0o644); err != nil {
		t.Fatal(err)
	}
	status, err := f.manager.Start(t.Context(), "run_1")
	if err != nil || status.State != StateInstalling {
		t.Fatalf("start: %+v, %v", status, err)
	}
	ready := f.waitFor(t, StateReady)
	if f.installs(t) != 1 || !slices.Contains(ready.Output, "installed") || get(t, ready.URL) != "hello" {
		t.Fatalf("after the first start: %d installs, output %q", f.installs(t), ready.Output)
	}
	f.restart(t)
	if f.installs(t) != 1 {
		t.Fatal("setup ran again with nothing changed")
	}
	if err := os.WriteFile(filepath.Join(f.runs.folder, "package-lock.json"), []byte(`{"v":2}`), 0o644); err != nil {
		t.Fatal(err)
	}
	f.restart(t)
	if f.installs(t) != 2 {
		t.Fatalf("setup did not run after the lockfile changed: %d installs", f.installs(t))
	}
	if _, err := f.manager.Reinstall(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateReady)
	if f.installs(t) != 3 {
		t.Fatalf("Reinstall did not run setup: %d installs", f.installs(t))
	}
	// Setup writes generated folders only.
	if _, err := os.Stat(filepath.Join(f.runs.folder, "source.txt")); !os.IsNotExist(err) {
		t.Fatalf("setup wrote a source file: %v", err)
	}
}

// A failed setup crashes the preview with its output, and no server starts.
func TestFailedSetupKeepsTheServerFromStarting(t *testing.T) {
	f := newPreviewFixture(t, setupDeclaration("./server install-fail"))
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	crashed := f.waitFor(t, StateCrashed)
	if crashed.Reason != "the install exited with status 2" || !slices.Contains(crashed.Output, "no registry") || crashed.URL != "" {
		t.Fatalf("crash %+v", crashed)
	}
	if f.openRecords(t) != 0 {
		t.Fatal("the failed install's record is open")
	}
}

// Setup waits for the agent commands running in the folder, and can be
// stopped while it waits or runs.
func TestSetupWaitsForTheRunsCommands(t *testing.T) {
	f := newPreviewFixture(t, setupDeclaration("./server install"))
	command, err := f.manager.cfg.Sandboxes.(testSandboxes).gates.Share(t.Context(), f.runs.folder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	// Long enough for an install that does not wait to have finished.
	time.Sleep(1500 * time.Millisecond)
	waiting := f.manager.Status("run_1")
	if waiting.State != StateInstalling || f.installs(t) != 0 || !slices.Contains(waiting.Output, "Waiting for the run's commands to finish before installing") {
		t.Fatalf("setup did not wait: %+v, %d installs", waiting, f.installs(t))
	}
	if stopped, err := f.manager.Stop(t.Context(), "run_1"); err != nil || stopped.State != StateStopped {
		t.Fatalf("stop while waiting: %+v, %v", stopped, err)
	}
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	command()
	f.waitFor(t, StateReady)
	if f.installs(t) != 1 {
		t.Fatalf("%d installs", f.installs(t))
	}
}
