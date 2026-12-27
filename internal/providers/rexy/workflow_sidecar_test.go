package rexy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorkflowTurnReturnsOfferedProposals(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "sidecar")
	script := `#!/bin/sh
[ "$#" = 1 ] && [ "$1" = '--workflow-turn-v1' ] || exit 3
/bin/cat >/dev/null
printf '%s\n' '{"kind":"draft","text":"Checking"}' '{"kind":"proposals","invocation":"fixture","id":"result-1","calls":[{"name":"read","arguments":{"path":"README.md"}}]}'
`
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	turn := workflowTurn{
		Invocation: "fixture",
		Model:      "fixture-model",
		Tools: []workflowTool{{
			Name:        "read",
			Version:     "1",
			Description: "Read a workspace file",
			Arguments:   []byte(`{"type":"object"}`),
		}},
	}
	var draft strings.Builder
	event, err := runWorkflowTurn(context.Background(), binary, turn, func(delta string) {
		draft.WriteString(delta)
	})
	if err != nil {
		t.Fatal(err)
	}
	if event.Kind != "proposals" || event.ID != "result-1" || len(event.Calls) != 1 || event.Calls[0].Name != "read" {
		t.Fatalf("unexpected result: %#v", event)
	}
	if draft.String() != "Checking" {
		t.Fatalf("unexpected draft: %q", draft.String())
	}
}

func TestWorkflowEventsRejectInvalidProposals(t *testing.T) {
	offered := map[string]struct{}{"read": {}}
	for _, scenario := range []struct {
		name   string
		stream string
	}{
		{"wrong invocation", `{"kind":"proposals","invocation":"other","id":"1","calls":[{"name":"read","arguments":{}}]}`},
		{"unoffered tool", `{"kind":"proposals","invocation":"fixture","id":"1","calls":[{"name":"write","arguments":{}}]}`},
		{"nonobject arguments", `{"kind":"proposals","invocation":"fixture","id":"1","calls":[{"name":"read","arguments":[]}]}`},
		{"unexpected authority field", `{"kind":"proposals","invocation":"fixture","id":"1","calls":[{"name":"read","arguments":{},"lease":"other"}]}`},
		{"missing terminal", `{"kind":"draft","text":"Checking"}`},
		{"late draft", "{\"kind\":\"reply\",\"invocation\":\"fixture\",\"id\":\"1\",\"text\":\"Done\"}\n{\"kind\":\"draft\",\"text\":\"late\"}"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			event, err := readWorkflowEvents(strings.NewReader(scenario.stream), "fixture", offered, nil)
			if err == nil || event.Kind != "" {
				t.Fatalf("unexpected result: %#v, error: %v", event, err)
			}
		})
	}
}
