package agenttools

import "testing"

func TestShellTool(t *testing.T) {
	want := Tool{Name: Shell, Runner: Kingdom, ChangesWorkspace: true}
	if got, ok := Lookup("shell"); !ok || got != want {
		t.Fatalf("Lookup(shell) = %+v, %v; want %+v", got, ok, want)
	}
}
