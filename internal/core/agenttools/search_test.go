package agenttools

import "testing"

// OpenCode runs search itself; it names no files and changes none.
func TestSearchTool(t *testing.T) {
	if got, ok := Lookup(WebSearch); !ok || got != (Tool{Name: WebSearch, Runner: OpenCode}) {
		t.Fatalf("Lookup(%q) = %+v, %v", WebSearch, got, ok)
	}
}
