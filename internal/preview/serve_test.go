//go:build darwin || linux

package preview

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// An agent that opens the app asks for it to run: Serve starts a stopped
// preview and returns once it answers.
func TestServeStartsAStoppedPreviewAndWaitsUntilItAnswers(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	status, err := f.manager.Serve(t.Context(), "run_1")
	if err != nil || status.State != StateReady {
		t.Fatalf("serve: %+v, %v", status, err)
	}
	if body := get(t, status.URL); body != "hello" {
		t.Fatalf("the preview answered %q", body)
	}
	if origin := f.manager.Origin("run_1"); origin+"/" != status.URL {
		t.Fatalf("origin %q for %q", origin, status.URL)
	}
	if origin := f.manager.Origin("run_other"); origin != "" {
		t.Fatalf("a run without a preview has origin %q", origin)
	}
	again, err := f.manager.Serve(t.Context(), "run_1")
	if err != nil || again.URL != status.URL {
		t.Fatalf("serve while ready: %+v, %v", again, err)
	}
}

// A crashed preview is started again once; if it crashes again, the crash
// and its output come back for the agent to fix.
func TestServeRestartsACrashedPreviewAndReportsACrashAgain(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("exit", ""))
	if _, err := f.manager.Start(t.Context(), "run_1"); err != nil {
		t.Fatal(err)
	}
	f.waitFor(t, StateCrashed)
	_, err := f.manager.Serve(t.Context(), "run_1")
	var notServing *NotServingError
	if !errors.As(err, &notServing) {
		t.Fatalf("serve a crashing preview: %v", err)
	}
	if notServing.Status.State != StateCrashed || notServing.Status.Reason != "the server exited with status 3" || !slices.Contains(notServing.Status.Output, "boom") {
		t.Fatalf("crash %+v", notServing.Status)
	}
	var launches int
	if err := f.db.QueryRow(`SELECT count(*) FROM preview_service_instances`).Scan(&launches); err != nil || launches != 2 {
		t.Fatalf("the crashed preview launched %d times, want once more after the first crash: %v", launches, err)
	}
}

// A run without kingdom.yaml has nothing to serve, and says why.
func TestServeReportsAMissingDeclaration(t *testing.T) {
	f := newPreviewFixture(t, serveDeclaration("serve", ""))
	if err := os.Remove(filepath.Join(f.runs.folder, DeclarationFile)); err != nil {
		t.Fatal(err)
	}
	_, err := f.manager.Serve(t.Context(), "run_1")
	var startErr *StartError
	if !errors.As(err, &startErr) {
		t.Fatalf("serve without kingdom.yaml: %v", err)
	}
}
