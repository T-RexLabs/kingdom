package opencode

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"kingdom/internal/core/agenttools"
)

// Every tool OpenCode runs works through Kingdom: the call does its job, its
// grant records whether the tool can change the workspace, and its receipt
// closes. A search can't reach its service from a test, so it fails after its
// grant, and its receipt says so. A tool added to the registry without a case
// here fails the test.
func TestStockEveryRegisteredOpenCodeToolRunsThroughItsGrant(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	workspace := realTempDir(t)
	writeFile(t, "alpha NEEDLE\n", workspace, "notes.txt")
	writeFile(t, "old edit\n", workspace, "edit.txt")
	writeFile(t, "old\n", workspace, "patch.txt")
	files := &scriptedTools{stockHarness: h, workspace: workspace}
	content := func(path, want string) func(*testing.T, string) {
		return func(t *testing.T, result string) {
			if raw, err := os.ReadFile(filepath.Join(workspace, path)); err != nil || string(raw) != want {
				t.Fatalf("%s=%q err=%v result=%q", path, raw, err, result)
			}
		}
	}
	shows := func(want string) func(*testing.T, string) {
		return func(t *testing.T, result string) {
			if !strings.Contains(result, want) {
				t.Fatalf("result %q does not show %q", result, want)
			}
		}
	}
	cases := map[string]struct {
		call    fakeToolCall
		model   string
		check   func(*testing.T, string)
		outcome string
	}{
		"write": {call: fakeToolCall{"write", map[string]any{"path": "written.txt", "content": "written\n"}}, check: content("written.txt", "written\n")},
		"edit":  {call: fakeToolCall{"edit", map[string]any{"path": "edit.txt", "oldString": "old edit", "newString": "new edit"}}, check: content("edit.txt", "new edit\n")},
		// OpenCode offers patch instead of edit and write to GPT models.
		"patch":     {call: fakeToolCall{"patch", map[string]any{"patchText": "*** Begin Patch\n*** Update File: patch.txt\n@@\n-old\n+new\n*** End Patch"}}, model: "fixture/gpt-scripted", check: content("patch.txt", "new\n")},
		"read":      {call: fakeToolCall{"read", map[string]any{"path": "notes.txt"}}, check: shows("1: alpha NEEDLE")},
		"glob":      {call: fakeToolCall{"glob", map[string]any{"pattern": "*.txt"}}, check: shows(filepath.Join(workspace, "notes.txt"))},
		"grep":      {call: fakeToolCall{"grep", map[string]any{"pattern": "NEEDLE"}}, check: shows(filepath.Join(workspace, "notes.txt"))},
		"websearch": {call: fakeToolCall{"websearch", map[string]any{"query": "sqlite wal mode"}}, check: shows("Unable to search the web for sqlite wal mode"), outcome: "failed"},
	}
	for _, tool := range agenttools.All() {
		if tool.Runner != agenttools.OpenCode {
			continue
		}
		t.Run(tool.Name, func(t *testing.T) {
			tc, ok := cases[tool.Name]
			if !ok {
				t.Fatalf("no case runs %s through Kingdom", tool.Name)
			}
			files.model = tc.model
			tc.check(t, files.call(t, tc.call)[0])
			var name, outcome string
			var changes bool
			var grants int
			if err := h.db.QueryRow(`SELECT count(*),max(tool),max(changes_workspace),max(COALESCE(outcome,'')) FROM provider_tool_grants WHERE binding_id=?`, "binding-"+lastInvocation(files)).Scan(&grants, &name, &changes, &outcome); err != nil {
				t.Fatal(err)
			}
			want := tc.outcome
			if want == "" {
				want = "completed"
			}
			if grants != 1 || name != tool.Name || changes != tool.ChangesWorkspace || outcome != want {
				t.Fatalf("grants=%d tool=%s changes_workspace=%t outcome=%q, want one %s %s grant with changes_workspace=%t", grants, name, changes, outcome, want, tool.Name, tool.ChangesWorkspace)
			}
		})
	}
}

// Git metadata can be read, but no tool that can change the workspace may
// change it. The refusal comes before admission, so no grant is recorded.
func TestStockToolsThatChangeTheWorkspaceCannotChangeGitMetadata(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	workspace := realTempDir(t)
	gitInit(t, workspace)
	config := filepath.Join(workspace, ".git", "config")
	before, err := os.ReadFile(config)
	if err != nil {
		t.Fatal(err)
	}
	files := &scriptedTools{stockHarness: h, workspace: workspace}
	if result := files.call(t, fakeToolCall{"read", map[string]any{"path": ".git/config"}})[0]; !strings.Contains(result, "[core]") {
		t.Fatalf("Git metadata cannot be read: %q", result)
	}
	for name, call := range map[string]fakeToolCall{
		"write": {"write", map[string]any{"path": ".git/config", "content": "planted\n"}},
		"edit":  {"edit", map[string]any{"path": ".git/config", "oldString": "[core]", "newString": "[planted]"}},
	} {
		t.Run(name, func(t *testing.T) {
			if result := files.call(t, call)[0]; !strings.Contains(result, "Git metadata and cannot be changed") {
				t.Fatalf("the change was not refused: %q", result)
			}
			var grants int
			if err := h.db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE binding_id=?`, "binding-"+lastInvocation(files)).Scan(&grants); err != nil || grants != 0 {
				t.Fatalf("a refused change was granted: %d %v", grants, err)
			}
		})
	}
	if after, err := os.ReadFile(config); err != nil || string(after) != string(before) {
		t.Fatalf("Git metadata changed: %q %v", after, err)
	}
}

// lastInvocation names the invocation of the scripted tools' last request.
func lastInvocation(f *scriptedTools) string {
	return "inv-files-" + strconv.Itoa(f.requests)
}
