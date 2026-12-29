package agenttools

import "testing"

// Kingdom runs the page tools, and none changes the workspace: the app they
// drive serves a read-only copy, so they owe no receipt debt and never make
// an attempt unsafe to repeat.
func TestPageTools(t *testing.T) {
	for _, name := range []string{PageOpen, PageSnapshot, PageClick, PageType, PagePress, PageResize, PageConsole, PageScreenshot} {
		want := Tool{Name: name, Runner: Kingdom}
		if got, ok := Lookup(name); !ok || got != want {
			t.Fatalf("Lookup(%s) = %+v, %v; want %+v", name, got, ok, want)
		}
		if !IsPage(name) {
			t.Fatalf("%s is not a page tool", name)
		}
	}
	for _, name := range []string{ShowcasePublish, Shell, "read", "page_", "page_open "} {
		if IsPage(name) {
			t.Fatalf("%s counts as a page tool", name)
		}
	}
}
