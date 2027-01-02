package agenttools

import "testing"

func TestFileTools(t *testing.T) {
	for _, want := range []Tool{
		{Name: "write", Runner: OpenCode, ChangesWorkspace: true, Paths: true},
		{Name: "edit", Runner: OpenCode, ChangesWorkspace: true, Paths: true},
		{Name: "patch", Runner: OpenCode, ChangesWorkspace: true, Paths: true},
		{Name: "read", Runner: OpenCode, Paths: true},
		{Name: "glob", Runner: OpenCode, Paths: true},
		{Name: "grep", Runner: OpenCode, Paths: true},
	} {
		if got, ok := Lookup(want.Name); !ok || got != want {
			t.Errorf("Lookup(%q) = %+v, %v; want %+v", want.Name, got, ok, want)
		}
	}
}
