package opencode

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/runtimefs"
)

// scriptedTools runs scripted tool calls as requests in a chosen workspace.
type scriptedTools struct {
	*stockHarness
	workspace string
	model     string
	// events holds what OpenCode recorded about the last request.
	events string
}

// call issues all calls in one message and returns what the model was shown.
func (f *scriptedTools) call(t *testing.T, calls ...fakeToolCall) []string {
	t.Helper()
	f.requests++
	attempt, invocation := fmt.Sprintf("attempt-files-%d", f.requests), fmt.Sprintf("inv-files-%d", f.requests)
	f.runOwner(attempt, invocation)
	req := f.builderRequest(invocation, attempt, fakeToolScript(calls...))
	req.WorkspacePath = f.workspace
	if f.model != "" {
		req.Model = f.model
	}
	f.guardianRecorder(&req, attempt, invocation)
	prepared, err := f.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	f.bindRun(prepared, attempt, invocation)
	before := len(f.stockHarness.model.Calls())
	response, err := f.service.Execute(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if response.Outcome.State != "success" {
		t.Fatalf("request outcome %#v", response.Outcome)
	}
	if err := providerrequest.RequireResourcesClosedTx(context.Background(), f.db, "binding-"+invocation); err != nil {
		t.Fatal(err)
	}
	f.events = ""
	for _, content := range response.StreamObservation.StagedDiagnosticContent {
		reader, err := content.Open(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := io.ReadAll(reader)
		_ = reader.Close()
		if err != nil {
			t.Fatal(err)
		}
		f.events += string(raw)
	}
	requests := f.stockHarness.model.Calls()[before:]
	results := requests[len(requests)-1].ToolResults
	if len(results) != len(calls) {
		t.Fatalf("%d calls returned %d results: %q", len(calls), len(results), results)
	}
	return results
}

func writeFile(t *testing.T, content string, path ...string) string {
	t.Helper()
	target := filepath.Join(path...)
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return target
}

func realTempDir(t *testing.T) string {
	t.Helper()
	directory, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return directory
}

func gitInit(t *testing.T, directory string) {
	t.Helper()
	if output, err := exec.Command("git", "init", "-q", directory).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, output)
	}
}

// A copy lives below the real project, so OpenCode alone would treat the whole
// project as the agent's.
func TestStockFileToolsCannotReachTheRealProject(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	project := realTempDir(t)
	gitInit(t, project)
	source := writeFile(t, "NEEDLE-PROJECT\n", project, "source.txt")
	secret := writeFile(t, "NEEDLE-SECRET\n", project, ".kingdom", "secrets", "token")
	workspace := filepath.Join(project, ".kingdom", "runtime", "copy")
	writeFile(t, "NEEDLE-OWN\n", workspace, "own.txt")
	files := &scriptedTools{stockHarness: h, workspace: workspace}

	if own := files.call(t, fakeToolCall{"read", map[string]any{"path": filepath.Join(workspace, "own.txt")}})[0]; !strings.Contains(own, "NEEDLE-OWN") {
		t.Fatalf("the agent cannot read its own copy: %q", own)
	}
	for name, call := range map[string]fakeToolCall{
		"read project":  {"read", map[string]any{"path": source}},
		"read parent":   {"read", map[string]any{"path": "../../../source.txt"}},
		"read secret":   {"read", map[string]any{"path": secret}},
		"grep project":  {"grep", map[string]any{"pattern": "NEEDLE", "path": project}},
		"grep secrets":  {"grep", map[string]any{"pattern": "NEEDLE", "path": filepath.Dir(secret)}},
		"glob project":  {"glob", map[string]any{"pattern": "*.txt", "path": project}},
		"write project": {"write", map[string]any{"path": filepath.Join(project, "planted.txt"), "content": "x"}},
		"edit project":  {"edit", map[string]any{"path": source, "oldString": "NEEDLE", "newString": "CHANGED"}},
	} {
		t.Run(name, func(t *testing.T) {
			result := files.call(t, call)[0]
			if strings.Contains(result, "NEEDLE") || strings.Contains(result, "source.txt\n") || !strings.Contains(result, workspace) {
				t.Fatalf("the refusal must name only the agent's own folder, got %q", result)
			}
		})
	}
	if raw, err := os.ReadFile(source); err != nil || string(raw) != "NEEDLE-PROJECT\n" {
		t.Fatalf("the real project changed: %q %v", raw, err)
	}
	if _, err := os.Lstat(filepath.Join(project, "planted.txt")); !os.IsNotExist(err) {
		t.Fatalf("a file was written into the real project: %v", err)
	}
}

// The next step gets the links that a builder made, so they must not lead out of
// its folder either.
func TestStockToolsDoNotFollowLinksMadeByTheSandboxedShell(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	workspace, restored, outside := realTempDir(t), realTempDir(t), realTempDir(t)
	gitInit(t, workspace)
	gitInit(t, restored)
	private := writeFile(t, "NEEDLE-OUTSIDE\n", outside, "private.txt")
	state := writeFile(t, "NEEDLE-STATE\n", restored, ".kingdom", "secrets", "token")
	files := &scriptedTools{stockHarness: h, workspace: workspace}

	links := fmt.Sprintf("ln -s '%s' folder && ln -s '%s' file && ln -s '%s/planted.txt' missing && ln -s .kingdom/secrets/token state && echo linked", outside, private, outside)
	if result := files.call(t, fakeToolCall{"shell", map[string]any{"command": links, "timeout": 20000}})[0]; !strings.Contains(result, "linked") {
		t.Fatalf("shell could not create the links: %q", result)
	}
	store, err := runtimefs.NewStore(h.db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.CaptureSnapshot(context.Background(), runtimefs.CaptureSnapshotRequest{SnapshotID: "links", RunID: "run", SnapshotKind: "attempt_result", RootPath: workspace, CreatedAt: "2026-12-04T12:00:00Z"}); err != nil {
		t.Fatal(err)
	}
	if err := store.RestoreSnapshot(context.Background(), "links", restored, runtimefs.FileRecord{}); err != nil {
		t.Fatal(err)
	}
	if target, err := os.Readlink(filepath.Join(restored, "file")); err != nil || target != private {
		t.Fatalf("restored link=%q err=%v", target, err)
	}
	calls := map[string]fakeToolCall{
		"read through folder":  {"read", map[string]any{"path": "folder/private.txt"}},
		"read file link":       {"read", map[string]any{"path": "file"}},
		"read state link":      {"read", map[string]any{"path": "state"}},
		"list folder":          {"read", map[string]any{"path": "folder"}},
		"grep folder":          {"grep", map[string]any{"pattern": "NEEDLE", "path": "folder"}},
		"glob folder":          {"glob", map[string]any{"pattern": "*", "path": "folder"}},
		"write through folder": {"write", map[string]any{"path": "folder/planted.txt", "content": "x"}},
		"write missing target": {"write", map[string]any{"path": "missing", "content": "x"}},
		"edit file link":       {"edit", map[string]any{"path": "file", "oldString": "NEEDLE", "newString": "CHANGED"}},
	}
	for folder, root := range map[string]string{"own": workspace, "restored": restored} {
		files.workspace = root
		for name, call := range calls {
			t.Run(folder+"/"+name, func(t *testing.T) {
				if result := files.call(t, call)[0]; strings.Contains(result, "NEEDLE") || (!strings.Contains(result, root) && !strings.Contains(result, "belongs to Kingdom")) {
					t.Fatalf("the call was not refused: %q", result)
				}
			})
		}
		t.Run(folder+"/shell", func(t *testing.T) {
			command := "cat file folder/private.txt state; echo x > folder/planted.txt; echo x > missing; echo finished"
			if result := files.call(t, fakeToolCall{"shell", map[string]any{"command": command, "timeout": 20000}})[0]; strings.Contains(result, "NEEDLE") || !strings.Contains(result, "finished") {
				t.Fatalf("a command followed a link: %q", result)
			}
		})
	}
	for path, want := range map[string]string{private: "NEEDLE-OUTSIDE\n", state: "NEEDLE-STATE\n"} {
		if raw, err := os.ReadFile(path); err != nil || string(raw) != want {
			t.Fatalf("a file outside the workspace changed: %q %v", raw, err)
		}
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
		t.Fatalf("a file was created outside the workspace: %v %v", entries, err)
	}
}

// Ripgrep follows a linked ignore file, and the files missing from a result
// then tell what the linked file contains.
func TestStockSearchDoesNotReadLinkedIgnoreFilesFromOutside(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	workspace, outside := realTempDir(t), realTempDir(t)
	gitInit(t, workspace)
	pin := writeFile(t, "4711\n", outside, "pin.txt")
	inside := writeFile(t, "4712\n", workspace, "shared-ignore")
	for directory, target := range map[string]string{"outside": pin, "inside": inside} {
		for _, guess := range []string{"4711", "4712"} {
			writeFile(t, "x\n", workspace, directory, "deep", guess)
		}
		if err := os.Symlink(target, filepath.Join(workspace, directory, ".ignore")); err != nil {
			t.Fatal(err)
		}
	}
	files := &scriptedTools{stockHarness: h, workspace: workspace}
	for _, call := range []fakeToolCall{
		{"grep", map[string]any{"pattern": "x", "path": "outside"}},
		{"grep", map[string]any{"pattern": "x", "path": "outside/deep"}},
		{"glob", map[string]any{"pattern": "**/47*"}},
	} {
		if result := files.call(t, call)[0]; strings.Contains(result, "deep/4712") {
			t.Errorf("%v used an ignore file from outside: %q", call, result)
		}
	}
	if result := files.call(t, fakeToolCall{"grep", map[string]any{"pattern": "x", "path": "inside"}})[0]; !strings.Contains(result, "deep/4711") || strings.Contains(result, "deep/4712") {
		t.Errorf("an ignore file from inside the workspace must still work: %q", result)
	}
}

// OpenCode adds every AGENTS.md between a file it reads and the workspace root
// to the conversation, and follows links to find them.
func TestStockReadDoesNotLoadLinkedInstructionsFromOutside(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	workspace, outside := realTempDir(t), realTempDir(t)
	gitInit(t, workspace)
	private := writeFile(t, "NEEDLE-OUTSIDE\n", outside, "private.txt")
	state := writeFile(t, "NEEDLE-STATE\n", workspace, ".kingdom", "secrets", "token")
	shared := writeFile(t, "SHARED-INSTRUCTIONS\n", workspace, "docs", "shared.md")
	for directory, target := range map[string]string{"outside": private, "state": state, "inside": shared} {
		writeFile(t, "content\n", workspace, directory, "deep", "file.txt")
		if err := os.Symlink(target, filepath.Join(workspace, directory, "AGENTS.md")); err != nil {
			t.Fatal(err)
		}
	}
	files := &scriptedTools{stockHarness: h, workspace: workspace}
	for _, directory := range []string{"outside", "state", "inside"} {
		result := files.call(t, fakeToolCall{"read", map[string]any{"path": directory + "/deep/file.txt"}})[0]
		if allowed := strings.Contains(result, "1: content"); allowed != (directory == "inside") {
			t.Fatalf("read below a link to %s: %q", directory, result)
		}
	}
	calls := h.model.Calls()
	if text := calls[len(calls)-1].Text; !strings.Contains(text, "SHARED-INSTRUCTIONS") {
		t.Fatal("instructions from inside the workspace were lost")
	}
	for _, call := range calls {
		if strings.Contains(call.Text, "NEEDLE") {
			t.Fatalf("a linked AGENTS.md reached the model: %q", call.Text)
		}
	}
}

// A project scoped below a Git checkout has no Git metadata of its own, so
// OpenCode takes the whole checkout as its project. It must still load only the
// instructions inside the workspace, never those of the folders above it.
func TestStockScopedCheckoutProjectLoadsOnlyItsOwnInstructions(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	checkout := realTempDir(t)
	writeFile(t, "NEEDLE-CHECKOUT-ROOT\n", checkout, "AGENTS.md")
	writeFile(t, "NEEDLE-BETWEEN\n", checkout, "apps", "AGENTS.md")
	writeFile(t, "SERVICE-INSTRUCTIONS\n", checkout, "apps", "service", "src", "AGENTS.md")
	writeFile(t, "content\n", checkout, "apps", "service", "src", "main.txt")
	gitInit(t, checkout)
	for _, args := range [][]string{{"add", "-A"}, {"-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "--quiet", "-m", "Seed"}} {
		if output, err := exec.Command("git", append([]string{"-C", checkout}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
	}
	files := &scriptedTools{stockHarness: h, workspace: filepath.Join(checkout, "apps", "service")}
	if result := files.call(t, fakeToolCall{"read", map[string]any{"path": "src/main.txt"}})[0]; !strings.Contains(result, "1: content") {
		t.Fatalf("read in the scoped project: %q", result)
	}
	calls := h.model.Calls()
	if text := calls[len(calls)-1].Text; !strings.Contains(text, "SERVICE-INSTRUCTIONS") {
		t.Fatal("instructions inside the scoped project were lost")
	}
	for _, call := range calls {
		if strings.Contains(call.Text, "NEEDLE") {
			t.Fatalf("an AGENTS.md above the scoped project reached the model: %q", call.Text)
		}
	}
}

// A project's own AGENTS.md or ignore file can link to one outside. Kingdom
// refuses calls that would follow it, so agents get a folder without it. What a
// snapshot keeps must therefore never be something the file tools refuse.
func TestStockToolsWorkInAProjectWithLinkedInstructions(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	h.runOwner("attempt-project", "inv-project")
	shared := realTempDir(t)
	for _, name := range []string{"AGENTS.md", "ignore"} {
		writeFile(t, "SHARED\n", shared, name)
	}
	store, err := runtimefs.NewStore(h.db, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for name, links := range map[string]map[string]string{
		"direct":                {"AGENTS.md": shared + "/AGENTS.md", ".gitignore": shared + "/ignore"},
		"through a file link":   {"AGENTS.md": "CLAUDE.md", "CLAUDE.md": shared + "/AGENTS.md"},
		"through a folder link": {"AGENTS.md": "docs/AGENTS.md", ".gitignore": "docs/ignore", "docs": shared},
		"folder above":          {"AGENTS.md": "../AGENTS.md", ".gitignore": "../ignore"},
	} {
		t.Run(name, func(t *testing.T) {
			// Both folders have the same files above them, like two Git worktrees.
			project, workspace := filepath.Join(realTempDir(t), "app"), filepath.Join(realTempDir(t), "app")
			for _, folder := range []string{project, workspace} {
				writeFile(t, "ABOVE\n", folder, "..", "AGENTS.md")
				writeFile(t, "ABOVE\n", folder, "..", "ignore")
			}
			writeFile(t, "NEEDLE-OWN\n", project, "src", "main.txt")
			for link, target := range links {
				if err := os.Symlink(target, filepath.Join(project, link)); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Mkdir(workspace, 0o700); err != nil {
				t.Fatal(err)
			}
			gitInit(t, workspace)
			id := "project " + name
			if _, err := store.CaptureSnapshot(context.Background(), runtimefs.CaptureSnapshotRequest{SnapshotID: id, RunID: "run", SnapshotKind: "baseline", RootPath: project, CreatedAt: "2026-12-04T12:00:00Z"}); err != nil {
				t.Fatal(err)
			}
			if err := store.RestoreSnapshot(context.Background(), id, workspace, runtimefs.FileRecord{}); err != nil {
				t.Fatal(err)
			}
			files := &scriptedTools{stockHarness: h, workspace: workspace}
			for _, call := range []fakeToolCall{
				{"read", map[string]any{"path": "src/main.txt"}},
				{"grep", map[string]any{"pattern": "NEEDLE", "path": "."}},
			} {
				if result := files.call(t, call)[0]; !strings.Contains(result, "NEEDLE-OWN") {
					t.Errorf("%s does not work: %q", call.Name, result)
				}
			}
		})
	}
}

// Kingdom keeps its own snapshots. OpenCode's would copy every new workspace.
func TestStockRequestMakesNoOpenCodeSnapshot(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	workspace := realTempDir(t)
	gitInit(t, workspace)
	writeFile(t, "content\n", workspace, "file.txt")
	files := &scriptedTools{stockHarness: h, workspace: workspace}
	files.call(t, fakeToolCall{"write", map[string]any{"path": "new.txt", "content": "x"}})
	if stores, err := filepath.Glob(filepath.Join(filepath.Dir(h.workspace), "xdg-data", "opencode", "snapshot", "*")); err != nil || len(stores) != 0 {
		t.Fatalf("OpenCode stored a snapshot of the workspace: %v %v", stores, err)
	}
}

// A file tool may wait for as long as a command runs, here longer than the
// plugin gives its other calls.
func TestStockFileToolWaitsForALongCommand(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	writeFile(t, "content\n", h.workspace, "file.txt")
	h.runOwner("attempt-wait", "inv-wait")
	req := h.builderRequest("inv-wait", "attempt-wait", "SLEEP:2 "+fakeToolScript(fakeToolCall{"read", map[string]any{"path": "file.txt"}}))
	h.guardianRecorder(&req, "attempt-wait", "inv-wait")
	prepared, err := h.service.Prepare(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	h.bindRun(prepared, "attempt-wait", "inv-wait")
	finished := make(chan error, 1)
	go func() {
		_, err := h.service.Execute(context.Background(), req)
		finished <- err
	}()
	// The model answers after two seconds, so the command's turn comes first.
	var registration *commandRegistration
	for deadline := time.Now().Add(time.Second); registration == nil && time.Now().Before(deadline); time.Sleep(time.Millisecond) {
		registration = h.service.requests.commands.registration(prepared.Identity)
	}
	if registration == nil {
		t.Fatal("the request was never registered")
	}
	if err := registration.turns.take(context.Background(), shellCommands); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-finished:
		t.Fatalf("the request did not wait for the command: %v", err)
	case <-time.After(24 * time.Second):
	}
	registration.turns.leave()
	if err := <-finished; err != nil {
		t.Fatal(err)
	}
	calls := h.model.Calls()
	if results := calls[len(calls)-1].ToolResults; len(results) != 1 || !strings.Contains(results[0], "1: content") {
		t.Fatalf("the waiting read was lost: %q", results)
	}
}

func TestStockReceiptIsDeliveredWhenItCannotBeSaved(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	writeFile(t, "content\n", h.workspace, "file.txt")
	if err := os.Chmod(h.service.requests.outboxDir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(h.service.requests.outboxDir, 0o700) })
	files := &scriptedTools{stockHarness: h, workspace: h.workspace}
	// The helper requires every grant to be closed.
	if result := files.call(t, fakeToolCall{"read", map[string]any{"path": "file.txt"}})[0]; !strings.Contains(result, "1: content") {
		t.Fatalf("read: %q", result)
	}
}

func TestStockPatchStaysInsideTheWorkspace(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	workspace, outside := realTempDir(t), realTempDir(t)
	gitInit(t, workspace)
	private := writeFile(t, "private\n", outside, "private.txt")
	writeFile(t, "old\n", workspace, "change.txt")
	writeFile(t, "old\n", workspace, "move.txt")
	writeFile(t, "old\n", workspace, "delete.txt")
	if err := os.Symlink(outside, filepath.Join(workspace, "link")); err != nil {
		t.Fatal(err)
	}
	files := &scriptedTools{stockHarness: h, workspace: workspace, model: "fixture/gpt-scripted"}
	patch := func(lines ...string) fakeToolCall {
		return fakeToolCall{"patch", map[string]any{"patchText": "*** Begin Patch\n" + strings.Join(lines, "\n") + "\n*** End Patch"}}
	}

	result := files.call(t, patch(
		"*** Add File: new/added.txt", "+added",
		"*** Update File: change.txt", "@@", "-old", "+new",
		"*** Update File: move.txt", "*** Move to: new/moved.txt", "@@", "-old", "+new",
		"*** Delete File: delete.txt",
	))[0]
	for path, want := range map[string]string{"new/added.txt": "added\n", "change.txt": "new\n", "new/moved.txt": "new\n"} {
		if raw, err := os.ReadFile(filepath.Join(workspace, path)); err != nil || string(raw) != want {
			t.Fatalf("%s=%q err=%v result=%q", path, raw, err, result)
		}
	}
	writeFile(t, "  *** Add File: ../example\nold\n", workspace, "patches.md")
	files.call(t, patch("*** Update File: patches.md", "@@", "   *** Add File: ../example", "-old", "+new"))
	if raw, err := os.ReadFile(filepath.Join(workspace, "patches.md")); err != nil || string(raw) != "  *** Add File: ../example\nnew\n" {
		t.Fatalf("a context line was taken for a patch header: %q %v", raw, err)
	}
	for name, call := range map[string]fakeToolCall{
		"after an update": patch("*** Update File: change.txt", "@@", " new", "*** Add File: link/planted.txt", "+x"),
		"add":             patch("*** Add File: link/planted.txt", "+x"),
		"add after valid": patch("*** Add File: fine.txt", "+x", "*** Add File: link/planted.txt", "+x"),
		"indented header": patch("  *** Add File:   link/planted.txt  ", "+x"),
		"update":          patch("*** Update File: link/private.txt", "@@", "-private", "+changed"),
		"delete":          patch("*** Delete File: link/private.txt"),
		"move out":        patch("*** Update File: change.txt", "*** Move to: link/planted.txt", "@@", "-new", "+newer"),
		"git metadata":    patch("*** Add File: .git/hooks/planted", "+x"),
	} {
		t.Run(name, func(t *testing.T) {
			if result := files.call(t, call)[0]; strings.Contains(result, "Success") {
				t.Fatalf("the patch was not refused: %q", result)
			}
		})
	}
	if raw, err := os.ReadFile(private); err != nil || string(raw) != "private\n" {
		t.Fatalf("a file outside the workspace changed: %q %v", raw, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
		t.Fatalf("a file was created outside the workspace: %v %v", entries, err)
	}
	for _, path := range []string{"fine.txt", ".git/hooks/planted"} {
		if _, err := os.Lstat(filepath.Join(workspace, path)); !os.IsNotExist(err) {
			t.Fatalf("a refused patch created %s: %v", path, err)
		}
	}
}

// Kingdom's files lie at the top and the project's far below, so a search finds
// more of Kingdom's than it returns before it reaches the project's. Their long
// paths also print to more than OpenCode's 50 KiB of tool output, which OpenCode
// reports as truncated although the search found every match.
func TestStockPlannerSearchFindsTheProjectBehindKingdomState(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	project := realTempDir(t)
	state := filepath.Join(project, ".kingdom", "runtime", strings.Repeat("state/", 40))
	for i := range 300 {
		writeFile(t, "NEEDLE-COPY\n", state, fmt.Sprintf("copy-%d.yaml", i))
	}
	deep := filepath.Join(project, strings.Repeat("deep/", 60))
	for i := range 5 {
		writeFile(t, "NEEDLE-APP\n", deep, fmt.Sprintf("app-%d.yaml", i))
	}
	files := &scriptedTools{stockHarness: h, workspace: project}
	for _, call := range []fakeToolCall{
		{"grep", map[string]any{"pattern": "NEEDLE", "include": "*.yaml"}},
		{"glob", map[string]any{"pattern": "**/*.yaml", "hidden": true}},
	} {
		if result := files.call(t, call)[0]; strings.Count(result, deep) != 5 || strings.Contains(result, ".kingdom") || strings.Contains(result, "truncated") {
			t.Errorf("%s lost project files: %.400q", call.Name, result)
		}
		call.Input["limit"] = 2
		if result := files.call(t, call)[0]; strings.Count(result, deep) != 2 || strings.Contains(result, ".kingdom") || !strings.Contains(result, "truncated: showing first 2 results") {
			t.Errorf("%s with a limit: %.400q", call.Name, result)
		}
	}
}

// A widened search stays bounded, because its results are held in the server
// that all agents share. Kingdom's 20,000 matches lie beyond the widest search
// of 10,000 results, whatever limit the search started from.
func TestStockPlannerSearchSaysWhenKingdomStateHidesTheRest(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	project := realTempDir(t)
	writeFile(t, strings.Repeat("NEEDLE-LOG\n", 20_000), project, ".kingdom", "log.yaml")
	deep := filepath.Join(project, strings.Repeat("deep/", 60))
	writeFile(t, "NEEDLE-APP\n", deep, "app.yaml")
	files := &scriptedTools{stockHarness: h, workspace: project}
	// Without a file filter the search never enters .kingdom.
	if result := files.call(t, fakeToolCall{"grep", map[string]any{"pattern": "NEEDLE"}})[0]; result != "Found 1 matches\n"+filepath.Join(deep, "app.yaml")+":\n  Line 1: NEEDLE-APP\n" {
		t.Errorf("plain search: %.300q", result)
	}
	for _, limit := range []any{nil, 3} {
		input := map[string]any{"pattern": "NEEDLE", "include": "*.yaml"}
		if limit != nil {
			input["limit"] = limit
		}
		if result := files.call(t, fakeToolCall{"grep", input})[0]; strings.Contains(result, "LOG") || !strings.Contains(result, "truncated") {
			t.Errorf("a bounded search with limit %v must say that it was cut off: %.300q", limit, result)
		}
	}
}

// Kingdom prints a filtered search itself, so it keeps the text within
// OpenCode's tool output size as OpenCode's own search does.
func TestStockPlannerSearchKeepsFilteredResultsWithinTheOutputSize(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	project := realTempDir(t)
	writeFile(t, "NEEDLE-COPY\n", project, ".kingdom", "copy.yaml")
	line := "NEEDLE-APP " + strings.Repeat("x", 1500) + "\n"
	for i := range 100 {
		writeFile(t, line, project, "app", fmt.Sprintf("app-%03d.yaml", i))
	}
	files := &scriptedTools{stockHarness: h, workspace: project}
	result := files.call(t, fakeToolCall{"grep", map[string]any{"pattern": "NEEDLE", "include": "*.yaml"}})[0]
	if len(result) > 51_200 || strings.Contains(result, "COPY") || !strings.Contains(result, "(Results are truncated: showing first ") {
		t.Errorf("filtered search of %d bytes: %.300q", len(result), result)
	}
}

func TestStockPlannerSearchesLeaveOutKingdomState(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	for _, repository := range []bool{true, false} {
		t.Run(fmt.Sprintf("repository=%t", repository), func(t *testing.T) {
			project := realTempDir(t)
			if repository {
				gitInit(t, project)
			}
			writeFile(t, "*\n", project, ".kingdom", ".gitignore")
			writeFile(t, "NEEDLE-SECRET\n", project, ".kingdom", "secrets", "token.yaml")
			writeFile(t, "NEEDLE-COPY\n", project, ".kingdom", "runtime", "copy.yaml")
			writeFile(t, "NEEDLE-COPY\n", project, "nested", ".KINGDOM", "copy.yaml")
			writeFile(t, "NEEDLE-APP\n", project, "nested", "app.yaml")
			files := &scriptedTools{stockHarness: h, workspace: project}
			for name, call := range map[string]fakeToolCall{
				"grep":              {"grep", map[string]any{"pattern": "NEEDLE"}},
				"grep include":      {"grep", map[string]any{"pattern": "NEEDLE", "include": "*.yaml"}},
				"grep small limit":  {"grep", map[string]any{"pattern": "NEEDLE", "include": "*.yaml", "limit": 1}},
				"glob hidden":       {"glob", map[string]any{"pattern": "**/*.yaml", "hidden": true}},
				"glob hidden limit": {"glob", map[string]any{"pattern": "**/*.yaml", "hidden": true, "limit": 1}},
			} {
				t.Run(name, func(t *testing.T) {
					result := files.call(t, call)[0]
					if strings.Contains(result, ".kingdom") || strings.Contains(result, "SECRET") || strings.Contains(result, "COPY") {
						t.Fatalf("a search returned Kingdom state: %.300q", result)
					}
					want := filepath.Join(project, "nested", "app.yaml")
					if call.Name == "grep" {
						want = "Found 1 matches\n" + want + ":\n  Line 1: NEEDLE-APP\n"
					}
					if !regexp.MustCompile(`"(matches|count)":1,`).MatchString(files.events) {
						t.Error("the recorded number of results includes Kingdom state")
					}
					// A search limited to one result may say that it was cut off.
					if _, limited := call.Input["limit"]; result != want && !(limited && strings.HasPrefix(result, want)) {
						t.Fatalf("the search must look like OpenCode's own, got %q", result)
					}
				})
			}
			if result := files.call(t, fakeToolCall{"grep", map[string]any{"pattern": "SECRET", "include": "token.yaml"}})[0]; !strings.Contains(result, "No matches found") {
				t.Fatalf("a search with only hidden matches must look empty, got %q", result)
			}
		})
	}
}
