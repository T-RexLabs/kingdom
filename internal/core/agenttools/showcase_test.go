package agenttools

import "testing"

func TestShowcaseTool(t *testing.T) {
	want := Tool{Name: ShowcasePublish, Runner: Kingdom}
	if got, ok := Lookup("showcase_publish"); !ok || got != want {
		t.Fatalf("Lookup(showcase_publish) = %+v, %v; want %+v", got, ok, want)
	}
}
