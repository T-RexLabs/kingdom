package agenttools

import "testing"

// Kingdom runs the run tools as reads that change no workspace.
func TestRunTools(t *testing.T) {
	for _, name := range []string{RunList, RunOpen, ScreenshotView} {
		want := Tool{Name: name, Runner: Kingdom}
		if got, ok := Lookup(name); !ok || got != want {
			t.Fatalf("Lookup(%s) = %+v, %v; want %+v", name, got, ok, want)
		}
		if IsPage(name) {
			t.Fatalf("%s counts as a page tool", name)
		}
	}
}
