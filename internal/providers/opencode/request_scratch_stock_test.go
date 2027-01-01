package opencode

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/processguardian"
)

func scriptedShell(command string) fakeToolCall {
	return fakeToolCall{Name: "shell", Input: map[string]any{"command": command, "timeout": 20000, "description": "fixture command"}}
}

// prepareShellRequest prepares a builder request under the real sandbox and
// returns the scratch directory its commands share.
func (h *stockHarness) prepareShellRequest(attempt, invocation, prompt string) (ExecuteRequest, string) {
	h.t.Helper()
	return h.prepareShellRequestInRun("run", attempt, invocation, prompt)
}

func (h *stockHarness) prepareShellRequestInRun(run, attempt, invocation, prompt string) (ExecuteRequest, string) {
	h.t.Helper()
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	h.runOwner(attempt, invocation)
	req := h.builderRequest(invocation, attempt, prompt)
	req.RunID = run
	h.guardianRecorder(&req, attempt, invocation)
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		h.t.Fatal(err)
	}
	h.bindRun(prepared, attempt, invocation)
	scratch := h.service.requests.registry.invocation(invocation).scratch
	if scratch == "" {
		h.t.Fatal("shell request has no scratch directory")
	}
	return req, scratch
}

func requireGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("request scratch outlived its request: %v", err)
	}
}

// serverTemporary is the directory OpenCode's own prompt line names.
func (h *stockHarness) serverTemporary() string {
	h.t.Helper()
	path, err := filepath.EvalSymlinks(filepath.Join(filepath.Dir(h.workspace), "tmp", "opencode"))
	if err != nil {
		h.t.Fatal(err)
	}
	return path
}

func TestStockRequestCommandsShareTheirScratchAndThePromptNamesIt(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	first := `echo kept > "$TMPDIR/kept" && mkdir -p "$HOME/.cache/kd" && echo cached > "$HOME/.cache/kd/entry" && printf 'TMPDIR=%s\n' "$TMPDIR"`
	second := `cat "$TMPDIR/kept" "$HOME/.cache/kd/entry"`
	req, scratch := h.prepareShellRequest("attempt-scratch", "inv-scratch", fakeTurnScript([]fakeToolCall{scriptedShell(first)}, []fakeToolCall{scriptedShell(second)}))
	response, err := h.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	tools := response.StreamObservation.Request.Terminal.Tools
	if len(tools) != 2 || tools[0].Status != "completed" || tools[1].Status != "completed" {
		t.Fatalf("commands did not complete: %#v", tools)
	}
	calls := h.model.Calls()
	results := calls[len(calls)-1].ToolResults
	if len(results) != 2 || !strings.Contains(results[1], "kept\ncached") {
		t.Fatalf("the second command did not find what the first left: %q", results)
	}
	variable, path := processguardian.SandboxTemporaryDirectory(scratch)
	if !strings.Contains(results[0], "TMPDIR="+path+"\n") {
		t.Fatalf("commands see a different temporary directory than %s: %q", path, results[0])
	}
	serverTemporary := h.serverTemporary()
	line := "  Temporary files: use " + variable + " (" + path + ")."
	for i, call := range calls {
		system := strings.Join(call.System, "\n")
		if strings.Contains(system, serverTemporary) || !strings.Contains(system, line) {
			t.Fatalf("model call %d was not told the request's temporary directory:\n%s", i, system)
		}
	}
	requireGone(t, scratch)
}

func TestStockRequestScratchIsPrivateToItsRequest(t *testing.T) {
	h := newStockHarness(t)
	t.Setenv("TMPDIR", t.TempDir())
	other, err := processguardian.CreateShellScratch(t.TempDir(), "another request")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(other, "secret"), []byte("another request\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := `cat "` + filepath.Join(other, "secret") + `" || echo refused`
	req, _ := h.prepareShellRequest("attempt-private", "inv-private", fakeTurnScript([]fakeToolCall{scriptedShell(command)}))
	if _, err := h.service.Execute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	calls := h.model.Calls()
	results := calls[len(calls)-1].ToolResults
	if len(results) != 1 || strings.Contains(results[0], "another request") || !strings.Contains(results[0], "refused") {
		t.Fatalf("a command read another request's scratch: %q", results)
	}
}

func TestStockDiscardedRequestReleasesItsScratch(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	_, scratch := h.prepareShellRequest("attempt-discard", "inv-discard", "TEXT:unused")
	if err := h.service.Discard(context.Background(), "inv-discard"); err != nil {
		t.Fatal(err)
	}
	requireGone(t, scratch)
}

func TestStockPlanningPromptHasNoTemporaryDirectory(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	if _, _, err := h.run("session-plan-temp", "op-plan-temp", "inv-plan-temp", h.planningRequest("inv-plan-temp", "op-plan-temp", "TEXT:planned")); err != nil {
		t.Fatal(err)
	}
	serverTemporary := h.serverTemporary()
	for i, call := range h.model.Calls() {
		system := strings.Join(call.System, "\n")
		if strings.Contains(system, serverTemporary) || strings.Contains(system, "Temporary files:") {
			t.Fatalf("planning call %d names a temporary directory:\n%s", i, system)
		}
	}
}

func TestStockParallelCommandsShareTheirRequestScratch(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	both := []fakeToolCall{scriptedShell(`echo first > "$TMPDIR/first"`), scriptedShell(`echo second > "$TMPDIR/second"`)}
	req, scratch := h.prepareShellRequest("attempt-parallel", "inv-parallel", fakeTurnScript(both, []fakeToolCall{scriptedShell(`cat "$TMPDIR/first" "$TMPDIR/second"`)}))
	if _, err := h.service.Execute(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	calls := h.model.Calls()
	results := calls[len(calls)-1].ToolResults
	if len(results) != 3 || !strings.Contains(results[2], "first\nsecond") {
		t.Fatalf("parallel commands did not share their request's scratch: %q", results)
	}
	requireGone(t, scratch)
}

func TestStockServiceStartReleasesTheScratchOfEndedRequests(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	_, scratch := h.prepareShellRequest("attempt-crashed", "inv-crashed", "TEXT:unused")
	// A request never outlives its process: the next service start releases
	// what a crash left held.
	h.startService(t)
	requireGone(t, scratch)
}

func TestStockRequestsOfOneRunShareTheirHome(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	execute := func(run, attempt, command string) string {
		t.Helper()
		req, _ := h.prepareShellRequestInRun(run, attempt, "inv-"+attempt, fakeTurnScript([]fakeToolCall{scriptedShell(command)}))
		if _, err := h.service.Execute(context.Background(), req); err != nil {
			t.Fatal(err)
		}
		calls := h.model.Calls()
		results := calls[len(calls)-1].ToolResults
		if len(results) != 1 {
			t.Fatalf("results %q", results)
		}
		return results[0]
	}
	execute("run", "builder", `echo cached > "$XDG_CACHE_HOME/entry" && echo temp > "$TMPDIR/entry"`)
	if output := execute("run", "validator", `cat "$XDG_CACHE_HOME/entry"; test -e "$TMPDIR/entry" && echo leaked; true`); !strings.Contains(output, "cached") || strings.Contains(output, "leaked") {
		t.Fatalf("the run's next request saw %q, want its home's cache and a fresh temporary directory", output)
	}
	if output := execute("other-run", "other", `cat "$XDG_CACHE_HOME/entry" 2>/dev/null || echo missing`); !strings.Contains(output, "missing") {
		t.Fatalf("another run saw %q in its home", output)
	}
}
