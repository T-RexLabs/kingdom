package agenttools

import (
	"strings"
	"testing"
)

func TestRegistryNamesEveryToolOnce(t *testing.T) {
	seen := map[string]bool{}
	for _, tool := range All() {
		if tool.Name == "" || tool.Name != strings.TrimSpace(tool.Name) {
			t.Fatalf("tool name %q is not a plain name", tool.Name)
		}
		if seen[tool.Name] {
			t.Fatalf("tool %q is registered twice", tool.Name)
		}
		seen[tool.Name] = true
		if tool.Runner != OpenCode && tool.Runner != Kingdom {
			t.Fatalf("tool %q has unknown runner %q", tool.Name, tool.Runner)
		}
		found, ok := Lookup(tool.Name)
		if !ok || found != tool {
			t.Fatalf("Lookup(%q) = %+v, %v; want %+v", tool.Name, found, ok, tool)
		}
	}
}

func TestLookupRefusesUnknownTools(t *testing.T) {
	for _, name := range []string{"", "bash", "apply_patch", "webfetch", "Read", " read"} {
		if tool, ok := Lookup(name); ok {
			t.Fatalf("Lookup(%q) = %+v; want no tool", name, tool)
		}
	}
}

func TestAllReturnsACopy(t *testing.T) {
	tools := All()
	tools[0].Name = "changed"
	if All()[0].Name == "changed" {
		t.Fatal("All exposes the registry to callers")
	}
}
