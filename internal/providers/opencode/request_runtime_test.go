package opencode

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/execution/guardedshell"
	"kingdom/internal/execution/providerrequest"
)

// The plugin learns which tools exist only from Kingdom's tool registry, so it
// keeps and wraps exactly the tools Kingdom admits.
func TestPluginEnvironmentNamesEveryRegisteredTool(t *testing.T) {
	runtime, err := newRequestRuntime(providerrequest.NewAuthority(nil, nil), nil, nil, t.TempDir(), guardedshell.SandboxConfig{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runtime.close(context.Background()) })
	var value string
	found := 0
	for _, entry := range runtime.environment([]string{"KINGDOM_TOOLS=stale"}, "instance") {
		if name, v, _ := strings.Cut(entry, "="); name == "KINGDOM_TOOLS" {
			value = v
			found++
		}
	}
	if found != 1 {
		t.Fatalf("KINGDOM_TOOLS is set %d times, want once", found)
	}
	var got []pluginTool
	if err := json.Unmarshal([]byte(value), &got); err != nil {
		t.Fatalf("KINGDOM_TOOLS=%s: %v", value, err)
	}
	all := agenttools.All()
	if len(got) != len(all) {
		t.Fatalf("plugin is told %d tools, registry has %d: %s", len(got), len(all), value)
	}
	for i, tool := range all {
		if got[i] != (pluginTool{Name: tool.Name, Runner: string(tool.Runner)}) {
			t.Fatalf("plugin tool %d is %+v, want %s run by %s", i, got[i], tool.Name, tool.Runner)
		}
	}
}
