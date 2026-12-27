package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"kingdom/internal/providers/provider"
	"kingdom/internal/securefs"
)

func globProposal(raw string) workflowProposal {
	return workflowProposal{Name: "glob", Arguments: json.RawMessage(raw)}
}

func TestWorkflowGlobRejectsInvalidInput(t *testing.T) {
	for _, raw := range []string{
		`{"directory":"..","pattern":"*"}`,
		`{"directory":".","pattern":"x/*.go"}`,
		`{"directory":".","pattern":"["}`,
		`{"directory":".","pattern":null}`,
		`{"directory":".","pattern":"*","pattern":"*.go"}`,
	} {
		t.Run(raw, func(t *testing.T) {
			if _, err := parseWorkflowGlob(workflowCall{Proposal: globProposal(raw)}); err == nil {
				t.Fatal("accepted invalid glob arguments")
			}
		})
	}
}

func TestWorkflowExecutorGlobReturnsOnlyAuthorizedNamesAfterSettlement(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	for _, relative := range []string{"src/allowed.go", "src/private.go", "internal-only/secret.go", ".git/config.go"} {
		filename := filepath.Join(req.WorkspacePath, filepath.FromSlash(relative))
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	executor.authorizePath = func(_ context.Context, _ provider.ExecuteRequest, tool, path string) error {
		if tool != "glob" {
			t.Fatalf("unexpected policy tool %q", tool)
		}
		switch path {
		case ".", "src", "src/allowed.go":
			return nil
		default:
			return ErrWorkflowPathDenied
		}
	}
	turns := 0
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		turns++
		if turns == 1 {
			return workflowEvent{Kind: "proposals", Calls: []workflowProposal{globProposal(`{"directory":".","pattern":"*.go"}`)}}, nil
		}
		var settled int
		if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE tool='glob' AND outcome='completed'`).Scan(&settled); err != nil || settled != 1 {
			t.Fatalf("glob result arrived before a durable receipt: %d, %v", settled, err)
		}
		if len(turn.Messages) != 3 || turn.Messages[2].Text != `["src/allowed.go"]` {
			t.Fatalf("unexpected glob output: %+v", turn.Messages)
		}
		answer := "Found one file."
		return workflowEvent{Kind: "reply", ID: "model-reply", Text: &answer}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	obs := response.StreamObservation
	if obs.ReleaseContent != nil {
		t.Cleanup(func() { _ = obs.ReleaseContent() })
	}
	if err != nil || turns != 2 || obs.Request == nil || len(obs.Request.Terminal.Tools) != 1 || obs.Request.Terminal.Tools[0].Name != "glob" {
		t.Fatalf("unexpected tool evidence: %+v, %v", obs.Request, err)
	}
}

func TestWorkflowGlobCapsMatches(t *testing.T) {
	directory := t.TempDir()
	for index := 0; index <= workflowGlobMatches; index++ {
		name := filepath.Join(directory, fmt.Sprintf("%03d.txt", index))
		if err := os.WriteFile(name, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	root, err := securefs.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	search := workflowGlobSearch{root: root, pattern: "*.txt", authorize: func(context.Context, string) error { return nil }}
	if err := search.visit(t.Context(), "."); !errors.Is(err, securefs.ErrLimitExceeded) || len(search.matches) != workflowGlobMatches {
		t.Fatalf("matches = %d, error = %v", len(search.matches), err)
	}
}
