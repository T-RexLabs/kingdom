//go:build darwin || linux

package preview

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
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

// A FIFO an agent leaves as a setup input or kingdom.yaml cannot hold the
// preview: the start is refused at once.
func TestSetupInputThatIsAFIFOIsRefused(t *testing.T) {
	f := newPreviewFixture(t, setupDeclaration("./server install"))
	if err := syscall.Mkfifo(filepath.Join(f.runs.folder, "package-lock.json"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { _, err := f.manager.Start(t.Context(), "run_1"); done <- err }()
	select {
	case err := <-done:
		var cannotStart *StartError
		if !errors.As(err, &cannotStart) || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("start: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a FIFO input held the start")
	}
	if err := os.Remove(filepath.Join(f.runs.folder, DeclarationFile)); err != nil {
		t.Fatal(err)
	}
	if err := syscall.Mkfifo(filepath.Join(f.runs.folder, DeclarationFile), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadDeclaration(f.runs.folder); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("a FIFO kingdom.yaml: %v", err)
	}
}

// A folder created again with the same lockfile has lost its installed
// packages, so its fingerprint differs.
func TestSetupFingerprintChangesWithTheFolder(t *testing.T) {
	parent := t.TempDir()
	folder := filepath.Join(parent, "target")
	setup := Setup{Command: "npm ci", Inputs: []string{"package-lock.json"}}
	write := func() {
		t.Helper()
		if err := os.MkdirAll(folder, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, "package-lock.json"), []byte(`{"v":1}`), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write()
	first, err := setupFingerprint(folder, setup)
	if err != nil {
		t.Fatal(err)
	}
	if again, err := setupFingerprint(folder, setup); err != nil || again != first {
		t.Fatalf("an unchanged folder's fingerprint changed: %v", err)
	}
	if err := os.Rename(folder, filepath.Join(parent, "old")); err != nil {
		t.Fatal(err)
	}
	write()
	if recreated, err := setupFingerprint(folder, setup); err != nil || recreated == first {
		t.Fatalf("a folder created again kept its fingerprint: %v", err)
	}
}

// An install runs to its end with no one viewing it; only the server it
// leads to pauses.
func TestSetupIsNotPausedWhileNoOneViews(t *testing.T) {
	f := newPreviewFixture(t, setupDeclaration("./server install"))
	f.manager.cfg.IdleTimeout = 200 * time.Millisecond
	command, err := f.manager.cfg.Sandboxes.(testSandboxes).gates.Share(t.Context(), f.runs.folder)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(600 * time.Millisecond)
	if status := f.manager.Status("run_1"); status.State != StateInstalling {
		t.Fatalf("an unviewed install was paused: %+v", status)
	}
	command()
	f.waitFor(t, StatePaused)
	if f.installs(t) != 1 {
		t.Fatalf("%d installs", f.installs(t))
	}
}

// The install folder each lockfile implies exists before the install, as
// Linux and Windows need; no other folder is created.
func TestCreateInstallFoldersMakesOnlyWhatTheInputsImply(t *testing.T) {
	folder := t.TempDir()
	if err := os.Mkdir(filepath.Join(folder, "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := createInstallFolders(folder, []string{"package-lock.json", filepath.Join("api", "uv.lock"), "go.sum"}); err != nil {
		t.Fatal(err)
	}
	entries, _ := os.ReadDir(folder)
	api, _ := os.ReadDir(filepath.Join(folder, "api"))
	if len(entries) != 2 || entries[1].Name() != "node_modules" || len(api) != 1 || api[0].Name() != ".venv" {
		t.Fatalf("created %v and api/%v", entries, api)
	}
}
