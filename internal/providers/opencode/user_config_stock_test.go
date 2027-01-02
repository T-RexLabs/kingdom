package opencode

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The user's own OpenCode setup belongs to their own sessions. Kingdom's server
// must not start their MCP servers or plugins, or add their instructions.
func TestStockServerLeavesOutTheUsersOwnOpenCodeSetup(t *testing.T) {
	t.Parallel()
	markers := t.TempDir()
	h := newStockHarnessWith(t, func(h *stockHarness, account stockHome) {
		writeTestFile(t, filepath.Join(account.config, "opencode.json"), `{
			"mcp": {"personal": {"type": "local", "command": ["/bin/sh", "-c", "echo started >> `+filepath.Join(markers, "mcp")+`"], "enabled": true}}
		}`)
		writeTestFile(t, filepath.Join(account.config, "plugins", "personal.js"), `import fs from "node:fs"
export default { id: "personal", setup(ctx) { fs.appendFileSync(`+"`"+filepath.Join(markers, "plugin")+"`"+`, ctx.location.directory + "\n"); return () => {} } }
`)
		writeTestFile(t, filepath.Join(account.config, "AGENTS.md"), "PERSONAL GLOBAL AGENTS\n")
		writeTestFile(t, filepath.Join(account.home, ".claude", "CLAUDE.md"), "PERSONAL CLAUDE\n")
		for _, root := range []string{filepath.Join(account.home, ".claude"), filepath.Join(account.home, ".agents"), account.config} {
			writeTestFile(t, filepath.Join(root, "skills", "personal", "SKILL.md"), "---\nname: personal\ndescription: PERSONAL SKILL\n---\nbody\n")
		}
	})
	if _, response, err := h.run("session-1", "op-1", "inv-1", h.planningRequest("inv-1", "op-1", "TEXT:hello")); err != nil || response.Outcome.State != "success" {
		t.Fatalf("request outcome %#v: %v", response.Outcome, err)
	}
	call := h.model.Calls()[0]
	for _, personal := range []string{"PERSONAL GLOBAL AGENTS", "PERSONAL CLAUDE", "PERSONAL SKILL"} {
		if strings.Contains(call.Text, personal) {
			t.Fatalf("the model was shown %q", personal)
		}
	}
	if tools := slices.Sorted(slices.Values(call.Tools)); !slices.Equal(tools, []string{"glob", "grep", "page_click", "page_console", "page_open", "page_press", "page_read", "page_resize", "page_snapshot", "page_type", "read", "run_list", "run_open", "showcase_publish", "websearch"}) {
		t.Fatalf("planning tools %v", tools)
	}
	for _, marker := range []string{"mcp", "plugin"} {
		if _, err := os.Stat(filepath.Join(markers, marker)); !os.IsNotExist(err) {
			t.Fatalf("the user's %s started: %v", marker, err)
		}
	}
	entries, err := os.ReadDir(serviceConfigDirectory(h.config.RuntimeRoot))
	if err != nil || len(entries) != 0 {
		t.Fatalf("Kingdom's configuration folder holds %v: %v", entries, err)
	}
}

// Kingdom serves every model the user's OpenCode can, including a provider
// the user defined themselves, with a key read from a file beside the config.
func TestStockUsersOwnProviderServesThroughKingdom(t *testing.T) {
	t.Parallel()
	h := newStockHarnessWith(t, func(h *stockHarness, account stockHome) {
		writeTestFile(t, filepath.Join(account.config, "secrets", "key"), "disposable")
		writeTestFile(t, filepath.Join(account.config, "opencode.jsonc"), `{
			// The user's own endpoint, in OpenCode's first configuration format.
			"provider": {"fixture": {"name": "Local Fixture", "npm": "@ai-sdk/openai-compatible",
				"options": {"baseURL": "`+h.model.URL()+`", "apiKey": "{file:secrets/key}"},
				"models": {"scripted": {"name": "scripted", "tool_call": true, "limit": {"context": 200000, "output": 4096}}}}},
		}`)
		h.config.Env = replaceServiceEnv(h.config.Env, "OPENCODE_CONFIG_CONTENT", "{}")
	})
	_, response, err := h.run("session-1", "op-1", "inv-1", h.planningRequest("inv-1", "op-1", "TEXT:hello"))
	if err != nil || response.Outcome.State != "success" || response.OutputPreview != "hello" {
		t.Fatalf("request through the user's provider: outcome %#v preview %q: %v", response.Outcome, response.OutputPreview, err)
	}
}

// OpenCode loads the AGENTS.md beside a file an agent reads, which Kingdom
// checks, and never a CLAUDE.md, which Kingdom does not.
func TestStockReadLoadsAgentsInstructionsAndNeverClaudeFiles(t *testing.T) {
	t.Parallel()
	h := newStockHarness(t)
	outside := filepath.Join(t.TempDir(), "outside.md")
	writeTestFile(t, outside, "OUTSIDE THE PROJECT\n")
	writeTestFile(t, filepath.Join(h.workspace, "linked", "notes.txt"), "notes\n")
	if err := os.Symlink(outside, filepath.Join(h.workspace, "linked", "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(h.workspace, "guided", "notes.txt"), "notes\n")
	writeTestFile(t, filepath.Join(h.workspace, "guided", "AGENTS.md"), "PROJECT GUIDANCE\n")
	for _, folder := range []string{"linked", "guided"} {
		if _, _, err := h.run("session-"+folder, "op-"+folder, "inv-"+folder, h.planningRequest("inv-"+folder, "op-"+folder, "READ:"+folder+"/notes.txt")); err != nil {
			t.Fatal(err)
		}
	}
	var shown strings.Builder
	for _, call := range h.model.Calls() {
		shown.WriteString(call.Text)
	}
	if strings.Contains(shown.String(), "OUTSIDE THE PROJECT") || !strings.Contains(shown.String(), "PROJECT GUIDANCE") {
		t.Fatalf("instructions shown with reads:\n%s", shown.String())
	}
}

// A provider the user turned off in their OpenCode is off in Kingdom too.
func TestStockUsersProviderRulesApplyInKingdom(t *testing.T) {
	t.Parallel()
	offered := func(h *stockHarness) bool {
		models, err := h.service.Models(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return slices.ContainsFunc(models, func(model Model) bool { return model.ProviderID == "fixture" })
	}
	if !offered(newStockHarness(t)) {
		t.Fatal("the fixture provider is not offered without a rule")
	}
	h := newStockHarnessWith(t, func(h *stockHarness, account stockHome) {
		writeTestFile(t, filepath.Join(account.config, "opencode.json"), `{"disabled_providers": ["fixture"]}`)
	})
	if offered(h) {
		t.Fatal("a provider the user disabled is offered")
	}
}
