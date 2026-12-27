package rexy

import (
	"encoding/json"
	"os"
	"slices"
	"testing"
)

func TestWorkflowHistoryMatchesSDKWireFixture(t *testing.T) {
	history := newWorkflowHistory("Inspect the workspace.")
	calls := history.bindCalls([]workflowProposal{
		{Name: "read", Arguments: json.RawMessage(`{"path":"README.md"}`)},
		{Name: "read", Arguments: json.RawMessage(`{"path":"go.mod"}`)},
	})
	results := []workflowCallResult{
		{Call: calls[0], Text: "Project overview", Truncated: true},
		{Call: calls[1], Text: "module kingdom"},
	}
	if err := history.appendCompleted(len(calls), results); err != nil {
		t.Fatal(err)
	}
	calls = history.bindCalls([]workflowProposal{{Name: "glob", Arguments: json.RawMessage(`{"pattern":"*.go"}`)}})
	if err := history.appendCompleted(len(calls), []workflowCallResult{{Call: calls[0], Text: "main.go"}}); err != nil {
		t.Fatal(err)
	}

	fixture, err := os.ReadFile("testdata/workflow_history.json")
	if err != nil {
		t.Fatal(err)
	}
	var turn workflowTurn
	if err := json.Unmarshal(fixture, &turn); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(history.messages, turn.Messages) {
		t.Fatalf("history = %#v, want %#v", history.messages, turn.Messages)
	}
}

func TestWorkflowHistoryRejectsUnsettledOrMismatchedBatch(t *testing.T) {
	for _, kind := range []string{"incomplete", "reordered", "old turn", "invalid arguments"} {
		t.Run(kind, func(t *testing.T) {
			history := newWorkflowHistory("Inspect the workspace.")
			calls := history.bindCalls([]workflowProposal{
				{Name: "read", Arguments: json.RawMessage(`{"path":"README.md"}`)},
				{Name: "read", Arguments: json.RawMessage(`{"path":"go.mod"}`)},
			})
			results := []workflowCallResult{{Call: calls[0]}, {Call: calls[1]}}
			switch kind {
			case "incomplete":
				results = results[:1]
			case "reordered":
				results[0], results[1] = results[1], results[0]
			case "old turn":
				results[1].Call.TurnInputSequence--
			case "invalid arguments":
				results[1].Call.Proposal.Arguments = json.RawMessage(`null`)
			}
			if err := history.appendCompleted(len(calls), results); err == nil {
				t.Fatal("accepted an invalid batch")
			}
			if len(history.messages) != 1 {
				t.Fatal("changed history after rejecting a batch")
			}
		})
	}
}
