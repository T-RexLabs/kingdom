package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/providers/provider"
	"kingdom/internal/securefs"
)

func editProposal(path, operation, oldText, newText string) workflowProposal {
	arguments, _ := json.Marshal(map[string]string{
		"path": path, "operation": operation, "old_text": oldText, "new_text": newText,
	})
	return workflowProposal{Name: "edit", Arguments: arguments}
}

func TestWorkflowExecutorEditsAfterGrantAndReportsAfterReceipt(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	path := filepath.Join(req.WorkspacePath, "notes.txt")
	if err := os.WriteFile(path, []byte("old text\n"), 0o640); err != nil {
		t.Fatal(err)
	}
	executor.authorizePath = func(_ context.Context, _ provider.ExecuteRequest, tool, path string) error {
		if tool != "edit" || path != "notes.txt" {
			return errors.New("unexpected path authorization")
		}
		return nil
	}
	turns := 0
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		turns++
		if turns == 1 {
			proposal := editProposal("notes.txt", "replace", "old", "new")
			return workflowEvent{Kind: "proposals", Calls: []workflowProposal{proposal}}, nil
		}
		var settled int
		err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE tool='edit' AND outcome='completed' AND native_started=1`).Scan(&settled)
		if err != nil || settled != 1 || len(turn.Messages) != 3 || turn.Messages[2].Text != "File contains the requested edit." {
			t.Fatalf("edit reached continuation without a settled receipt: %d, %v, %+v", settled, err, turn.Messages)
		}
		assertWorkflowEditText(t, path, "new text\n")
		answer := "Updated the notes."
		return workflowEvent{Kind: "reply", ID: "model-reply", Text: &answer}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	obs := response.StreamObservation
	if obs.ReleaseContent != nil {
		t.Cleanup(func() { _ = obs.ReleaseContent() })
	}
	if err != nil || turns != 2 || obs.Request == nil || len(obs.Request.Terminal.Tools) != 1 || obs.Request.Terminal.Tools[0].Name != "edit" {
		t.Fatalf("unexpected edit evidence: %+v, %v", obs.Request, err)
	}
}

func TestWorkflowEditDenialDoesNotGrantOrWrite(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		if len(turn.Messages) != 1 {
			t.Fatal("denied edit reached continuation")
		}
		proposal := editProposal("new.txt", "create", "", "forbidden")
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{proposal}}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	if release := response.StreamObservation.ReleaseContent; release != nil {
		t.Cleanup(func() { _ = release() })
	}
	if err == nil {
		t.Fatal("edit bypassed path policy")
	}
	var grants int
	if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("denied edit got a grant: %d, %v", grants, err)
	}
	if _, err := os.Stat(filepath.Join(req.WorkspacePath, "new.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("denied edit touched the target: %v", err)
	}
}

func TestWorkflowEditDoesNotRepairAncestors(t *testing.T) {
	dir := t.TempDir()
	obstruction := filepath.Join(dir, "existing")
	if err := os.WriteFile(obstruction, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := securefs.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, path := range []string{"existing/file.txt", "missing/file.txt"} {
		input := workflowEditInput{path: path, operation: "create", newText: "new"}
		if err := applyWorkflowEdit(t.Context(), root, input); err == nil {
			t.Fatalf("repaired an ancestor of %s", path)
		}
	}
	assertWorkflowEditText(t, obstruction, "keep")
	if _, err := os.Stat(filepath.Join(dir, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("created a missing parent: %v", err)
	}
}

func TestWorkflowEditRejectsProtectedOrOversizedInput(t *testing.T) {
	for _, proposal := range []workflowProposal{
		editProposal(".GIT/config", "create", "", "new"),
		editProposal(".kingdom/config.yaml", "replace", "old", "new"),
		editProposal("note.txt", "create", "", strings.Repeat("x", workflowEditLimit+1)),
	} {
		if _, err := parseWorkflowEdit(workflowCall{Proposal: proposal}); err == nil {
			t.Fatalf("accepted protected or oversized edit (%d bytes)", len(proposal.Arguments))
		}
	}
}

func TestWorkflowEditCannotFollowLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	target := filepath.Join(outside, "note.txt")
	if err := os.WriteFile(target, []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	links := map[string]string{"leaf.txt": target, "parent": outside}
	for name, destination := range links {
		if err := os.Symlink(destination, filepath.Join(dir, name)); err != nil {
			t.Skipf("symlink creation unavailable: %v", err)
		}
	}
	root, err := securefs.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, path := range []string{"leaf.txt", "parent/note.txt"} {
		input := workflowEditInput{path: path, operation: "replace", oldText: "old", newText: "new"}
		if err := applyWorkflowEdit(t.Context(), root, input); err == nil {
			t.Fatalf("edited through a symlink: %s", path)
		}
	}
	assertWorkflowEditText(t, target, "old")
}

func TestWorkflowEditLeavesMultipleMatchesUnchanged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	if err := os.WriteFile(path, []byte("aaaa"), 0o600); err != nil {
		t.Fatal(err)
	}
	root, err := securefs.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	input := workflowEditInput{path: "note.txt", operation: "replace", oldText: "aaa", newText: "new"}
	if err := applyWorkflowEdit(t.Context(), root, input); err == nil {
		t.Fatal("accepted overlapping matches")
	}
	assertWorkflowEditText(t, path, "aaaa")
}

func assertWorkflowEditText(t *testing.T, path, want string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil || string(data) != want {
		t.Fatalf("file = %q, want %q; error = %v", data, want, err)
	}
}
