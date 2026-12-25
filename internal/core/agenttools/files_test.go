package agenttools

import "testing"

func TestFileTools(t *testing.T) {
	for _, want := range []Tool{
		{Name: "write", Runner: OpenCode, ChangesWorkspace: true},
		{Name: "edit", Runner: OpenCode, ChangesWorkspace: true},
		{Name: "patch", Runner: OpenCode, ChangesWorkspace: true},
		{Name: "read", Runner: OpenCode},
		{Name: "glob", Runner: OpenCode},
		{Name: "grep", Runner: OpenCode},
	} {
		if got, ok := Lookup(want.Name); !ok || got != want {
			t.Errorf("Lookup(%q) = %+v, %v; want %+v", want.Name, got, ok, want)
		}
	}
}
