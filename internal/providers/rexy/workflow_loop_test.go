package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestWorkflowLoopContinuesWithSettledToolResult(t *testing.T) {
	turn := workflowTurn{Invocation: "req", Tools: []workflowTool{{Name: "read"}}}
	steps := 0
	model := func(_ context.Context, input workflowTurn, _ func(string)) (workflowEvent, error) {
		steps++
		switch steps {
		case 1:
			if input.Invocation != "req-turn-1" || len(input.Messages) != 1 || input.Messages[0].Text != "prompt" {
				t.Fatalf("unexpected first turn: %#v", input)
			}
			return workflowEvent{Kind: "proposals", Calls: []workflowProposal{
				{Name: "read", Arguments: json.RawMessage(`{"path":"README.md"}`)},
			}}, nil
		case 2:
			if input.Invocation != "req-turn-2" || len(input.Messages) != 3 || input.Messages[2].Text != "file contents" {
				t.Fatalf("unexpected continuation: %#v", input)
			}
			return workflowEvent{Kind: "reply", ID: "finished"}, nil
		default:
			t.Fatal("unexpected additional turn")
			return workflowEvent{}, nil
		}
	}
	run := func(_ context.Context, call workflowCall) (string, bool, error) {
		if steps != 1 || call.callID() != "turn-1-call-1" || call.Proposal.Name != "read" {
			t.Fatalf("unexpected call: %#v", call)
		}
		return "file contents", false, nil
	}
	result, err := runWorkflowLoop(t.Context(), turn, freshWorkflowCursor("prompt"), model, run, nil, nil)
	if err != nil || result.ID != "finished" || steps != 2 {
		t.Fatalf("result = %#v, error = %v, turns = %d", result, err, steps)
	}
}

func TestWorkflowLoopStopsBatchWhenToolSettlementFails(t *testing.T) {
	turn := workflowTurn{Tools: []workflowTool{{Name: "read"}}}
	proposal := workflowProposal{Name: "read", Arguments: json.RawMessage(`{}`)}
	modelTurns, executions := 0, 0
	model := func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
		modelTurns++
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{proposal, proposal}}, nil
	}
	unknown := errors.New("receipt not confirmed")
	run := func(context.Context, workflowCall) (string, bool, error) {
		executions++
		return "", false, unknown
	}
	_, err := runWorkflowLoop(t.Context(), turn, freshWorkflowCursor("prompt"), model, run, nil, nil)
	if !errors.Is(err, unknown) || modelTurns != 1 || executions != 1 {
		t.Fatalf("error = %v, turns = %d, executions = %d", err, modelTurns, executions)
	}
}

func TestWorkflowLoopRejectsEntireBatchWithUnofferedTool(t *testing.T) {
	turn := workflowTurn{Tools: []workflowTool{{Name: "read"}}}
	model := func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{
			{Name: "read", Arguments: json.RawMessage(`{"path":"notes.txt"}`)},
			{Name: "shell", Arguments: json.RawMessage(`{}`)},
		}}, nil
	}
	run := func(context.Context, workflowCall) (string, bool, error) {
		t.Fatal("a batch containing an unoffered tool reached execution")
		return "", false, nil
	}
	if _, err := runWorkflowLoop(t.Context(), turn, freshWorkflowCursor("prompt"), model, run, nil, nil); err == nil || !strings.Contains(err.Error(), "did not offer") {
		t.Fatalf("unexpected result: %v", err)
	}
}

func TestWorkflowLoopLastTurnDoesNotStartTools(t *testing.T) {
	turn := workflowTurn{Tools: []workflowTool{{Name: "read"}}}
	steps, executions := 0, 0
	model := func(_ context.Context, input workflowTurn, _ func(string)) (workflowEvent, error) {
		steps++
		if (len(input.Tools) == 0) != (steps == workflowMaxTurns) {
			t.Fatalf("turn %d has %d tool offers", steps, len(input.Tools))
		}
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{
			{Name: "read", Arguments: json.RawMessage(`{}`)},
		}}, nil
	}
	run := func(context.Context, workflowCall) (string, bool, error) {
		executions++
		return "ok", false, nil
	}
	_, err := runWorkflowLoop(t.Context(), turn, freshWorkflowCursor("prompt"), model, run, nil, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot execute") || steps != workflowMaxTurns || executions != workflowMaxTurns-1 {
		t.Fatalf("error = %v, turns = %d, executions = %d", err, steps, executions)
	}
}
