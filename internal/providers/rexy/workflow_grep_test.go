package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"kingdom/internal/providers/provider"
	"kingdom/internal/securefs"
)

func TestWorkflowGrepRejectsInvalidExpression(t *testing.T) {
	call := workflowCall{Proposal: workflowProposal{Name: "grep", Arguments: json.RawMessage(`{"directory":".","pattern":"["}`)}}
	if _, _, err := parseWorkflowGrep(call); err == nil {
		t.Fatal("accepted an invalid regular expression")
	}
}

func TestWorkflowExecutorGrepReturnsOnlyAuthorizedLocationsAfterSettlement(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	for name, text := range map[string]string{
		"allowed.txt": "header\r\nneedle private line text\r\nother\nneedle end",
		"denied.txt":  "needle\n",
		"binary.txt":  "needle\x00\n",
	} {
		if err := os.WriteFile(filepath.Join(req.WorkspacePath, name), []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
	}
	executor.authorizePath = func(_ context.Context, _ provider.ExecuteRequest, tool, path string) error {
		if tool != "grep" {
			t.Fatalf("unexpected policy tool %q", tool)
		}
		if path == "denied.txt" {
			return ErrWorkflowPathDenied
		}
		return nil
	}
	turns := 0
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		turns++
		if turns == 1 {
			proposal := workflowProposal{Name: "grep", Arguments: json.RawMessage(`{"directory":".","pattern":"^needle"}`)}
			return workflowEvent{Kind: "proposals", Calls: []workflowProposal{proposal}}, nil
		}
		var settled int
		if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE tool='grep' AND outcome='completed'`).Scan(&settled); err != nil || settled != 1 {
			t.Fatalf("grep result arrived before a durable receipt: %d, %v", settled, err)
		}
		if len(turn.Messages) != 3 || turn.Messages[2].Text != `[{"path":"allowed.txt","line":2},{"path":"allowed.txt","line":4}]` {
			t.Fatalf("unexpected grep output: %+v", turn.Messages)
		}
		answer := "Found two matches."
		return workflowEvent{Kind: "reply", ID: "model-reply", Text: &answer}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	obs := response.StreamObservation
	if obs.ReleaseContent != nil {
		t.Cleanup(func() { _ = obs.ReleaseContent() })
	}
	if err != nil || turns != 2 || obs.Request == nil || len(obs.Request.Terminal.Tools) != 1 || obs.Request.Terminal.Tools[0].Name != "grep" {
		t.Fatalf("unexpected tool evidence: %+v, %v", obs.Request, err)
	}
}

func TestWorkflowGrepSkipsOversizedFile(t *testing.T) {
	directory := t.TempDir()
	text := strings.Repeat("needle\n", workflowGrepFileBytes/7+1)
	if err := os.WriteFile(filepath.Join(directory, "large.txt"), []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	root, err := securefs.OpenRoot(directory)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	search := workflowGrepSearch{root: root, matcher: regexp.MustCompile("needle")}
	if err := search.scanFile(t.Context(), "large.txt"); err != nil || !search.skippedLargeFile || len(search.matches) != 0 {
		t.Fatalf("oversized file was not skipped: matches=%d skipped=%t err=%v", len(search.matches), search.skippedLargeFile, err)
	}
}

func TestWorkflowGrepPolicyFailureStopsContinuation(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	if err := os.WriteFile(filepath.Join(req.WorkspacePath, "note.txt"), []byte("needle"), 0o600); err != nil {
		t.Fatal(err)
	}
	policyErr := errors.New("path policy unavailable")
	executor.authorizePath = func(_ context.Context, _ provider.ExecuteRequest, _, path string) error {
		if path == "." {
			return nil
		}
		return policyErr
	}
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		if len(turn.Messages) != 1 {
			t.Fatal("policy failure reached continuation")
		}
		proposal := workflowProposal{Name: "grep", Arguments: json.RawMessage(`{"directory":".","pattern":"needle"}`)}
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{proposal}}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	if release := response.StreamObservation.ReleaseContent; release != nil {
		t.Cleanup(func() { _ = release() })
	}
	if !errors.Is(err, policyErr) {
		t.Fatalf("expected policy failure, got %v", err)
	}
	var failed int
	if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE tool='grep' AND outcome='failed'`).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("expected settled failure: %d, %v", failed, err)
	}
}
