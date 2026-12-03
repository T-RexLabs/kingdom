package opencode

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
)

// scriptedTools runs scripted tool calls as requests in a chosen workspace.
type scriptedTools struct {
	*stockHarness
	workspace string
	model     string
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

func TestStockFileToolsDoNotFollowALinkMadeByTheSandboxedShell(t *testing.T) {
	h := newStockHarness(t)
	h.service.probeShell = h.service.runner.(*processguardian.Runner).ProbeSandboxMode
	workspace, outside := realTempDir(t), realTempDir(t)
	gitInit(t, workspace)
	private := writeFile(t, "NEEDLE-OUTSIDE\n", outside, "private.txt")
	files := &scriptedTools{stockHarness: h, workspace: workspace}

	links := fmt.Sprintf("ln -s '%s' folder && ln -s '%s' file && ln -s '%s/planted.txt' missing && echo linked", outside, private, outside)
	if result := files.call(t, fakeToolCall{"shell", map[string]any{"command": links, "timeout": 20000}})[0]; !strings.Contains(result, "linked") {
		t.Fatalf("shell could not create the links: %q", result)
	}
	for name, call := range map[string]fakeToolCall{
		"read through folder":  {"read", map[string]any{"path": "folder/private.txt"}},
		"read file link":       {"read", map[string]any{"path": "file"}},
		"list folder":          {"read", map[string]any{"path": "folder"}},
		"grep folder":          {"grep", map[string]any{"pattern": "NEEDLE", "path": "folder"}},
		"glob folder":          {"glob", map[string]any{"pattern": "*", "path": "folder"}},
		"write through folder": {"write", map[string]any{"path": "folder/planted.txt", "content": "x"}},
		"write missing target": {"write", map[string]any{"path": "missing", "content": "x"}},
		"edit file link":       {"edit", map[string]any{"path": "file", "oldString": "NEEDLE", "newString": "CHANGED"}},
	} {
		t.Run(name, func(t *testing.T) {
			if result := files.call(t, call)[0]; strings.Contains(result, "NEEDLE") || !strings.Contains(result, workspace) {
				t.Fatalf("the call was not refused: %q", result)
			}
		})
	}
	if raw, err := os.ReadFile(private); err != nil || string(raw) != "NEEDLE-OUTSIDE\n" {
		t.Fatalf("a file outside the workspace changed: %q %v", raw, err)
	}
	if entries, err := os.ReadDir(outside); err != nil || len(entries) != 1 {
		t.Fatalf("a file was created outside the workspace: %v %v", entries, err)
	}
}

func TestStockPatchStaysInsideTheWorkspace(t *testing.T) {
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
	for name, call := range map[string]fakeToolCall{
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

func TestStockPlannerSearchesLeaveOutKingdomState(t *testing.T) {
	h := newStockHarness(t)
	for _, repository := range []bool{true, false} {
		t.Run(fmt.Sprintf("repository=%t", repository), func(t *testing.T) {
			project := realTempDir(t)
			if repository {
				gitInit(t, project)
			}
			writeFile(t, "*\n", project, ".kingdom", ".gitignore")
			writeFile(t, "NEEDLE-SECRET\n", project, ".kingdom", "secrets", "token.yaml")
			// More matches than a search returns, so they could hide the real one.
			for i := range 300 {
				writeFile(t, "NEEDLE-COPY\n", project, ".kingdom", "runtime", fmt.Sprintf("copy-%d.yaml", i))
			}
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
