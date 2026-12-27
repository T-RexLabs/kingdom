package rexy

import (
	"context"
	"crypto/rand"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/core/workflow"
	"kingdom/internal/providers/provider"
)

func managedTestClient(t *testing.T, backend string) *ManagedClient {
	t.Helper()
	bin := os.Getenv("KINGDOM_REXY_SERVER")
	if bin == "" {
		t.Skip("set KINGDOM_REXY_SERVER to the managed rexy-server candidate")
	}
	client, err := StartManaged(t.Context(), bin, filepath.Join(t.TempDir(), "state"), backend, "default", os.Getenv("KINGDOM_REXY_TEST_EFFORT"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := client.Close(); err != nil {
			t.Error(err)
		}
	})
	return client
}

func TestManagedWorkflowRead(t *testing.T) {
	backend, model := "offline", "offline"
	prompt := `:tools [{"name":"read","arguments":{"path":"notes.txt"}}]`
	if live := os.Getenv("KINGDOM_REXY_LIVE"); live != "" {
		backend = live
		model = os.Getenv("KINGDOM_REXY_TEST_MODEL")
		prompt = "Read notes.txt once using read. Return exactly the code in it. Do not edit any file."
	}
	client := managedTestClient(t, backend)
	db, executor, req := configureBoundWorkflowExecutor(t, "rexy", func(e *WorkflowExecutor, req *provider.ExecuteRequest) {
		e.managed = client
		e.model = model
		req.Model = backend + "/" + model
		req.System = "You are testing the repository reader. Follow the user's precise instructions."
		req.OpenPrompt = func(context.Context) (io.ReadCloser, error) { return io.NopCloser(strings.NewReader(prompt)), nil }
	})
	marker := "CODE-" + rand.Text()
	if err := os.WriteFile(filepath.Join(req.WorkspacePath, "notes.txt"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	result, err := executor.Execute(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	obs := result.StreamObservation
	defer obs.ReleaseContent()
	if err := providerexecution.RequireRequestTerminalMatch(obs); err != nil {
		t.Fatal(err)
	}
	if len(obs.Request.Terminal.Tools) != 1 || obs.Request.Terminal.Tools[0].Name != "read" {
		t.Fatal("missing read evidence")
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM provider_tool_grants WHERE outcome='completed' AND native_started=1").Scan(&count); err != nil || count != 1 {
		t.Fatalf("expected one receipt, got %d: %v", count, err)
	}
	reader, err := obs.TerminalTextOpener(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	data, err := io.ReadAll(reader)
	if err != nil || !strings.Contains(string(data), marker) {
		t.Fatalf("wrong response %q: %v", data, err)
	}
	t.Log(backend, model, "read and terminal receipt verified")
}

func TestManagedMixedBatchCannotEdit(t *testing.T) {
	client := managedTestClient(t, "offline")
	db, executor, req := configureBoundWorkflowExecutor(t, "rexy", func(e *WorkflowExecutor, req *provider.ExecuteRequest) {
		e.managed = client
		e.authorizePath = nil
		req.Model = "offline/fixture-model"
		req.OpenPrompt = func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader(`:tools [{"name":"edit","arguments":{"operation":"create","path":"bad","old_text":"","new_text":"wrong"}},{"name":"shell","arguments":{"command":"forbidden"}}]`)), nil
		}
	})
	result, err := executor.Execute(t.Context(), req)
	if result.StreamObservation.ReleaseContent != nil {
		defer result.StreamObservation.ReleaseContent()
	}
	if err == nil || !strings.Contains(err.Error(), "invalid_batch") {
		t.Fatalf("unexpected result %v", err)
	}
	var count int
	if err := db.QueryRow("SELECT count(*) FROM provider_tool_grants").Scan(&count); err != nil || count != 0 {
		t.Fatal("mixed batch was admitted")
	}
	if _, err := os.Stat(filepath.Join(req.WorkspacePath, "bad")); !os.IsNotExist(err) {
		t.Fatal("unauthorized edit")
	}
}

func TestManagedSessionsShareProcessButKeepRequestsSeparate(t *testing.T) {
	c := managedTestClient(t, "offline")
	if err := c.RequireModel(t.Context(), "missing"); err == nil {
		t.Fatal("accepted missing model")
	}
	_, e, req := configureBoundWorkflowExecutor(t, "rexy", func(e *WorkflowExecutor, req *provider.ExecuteRequest) {
		e.managed = c
		req.Model = "offline/fixture-model"
	})
	first, err := e.Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	req.InvocationID = "inv2"
	req.WorkspaceAccess, err = provider.NewWorkspaceAccess(req, workflow.NodeClassDelegatedExecution, provider.WorkspaceTools(req.Agent))
	if err != nil {
		t.Fatal(err)
	}
	second, err := e.Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	if first.Identity.Generation != second.Identity.Generation || first.Identity.ProfileID == second.Identity.ProfileID {
		t.Fatal("shared server must give each invocation a distinct binding")
	}
	for _, identity := range []providerexecution.RequestIdentity{first.Identity, second.Identity} {
		t.Run(identity.RequestID, func(t *testing.T) {
			t.Parallel()
			turn := workflowTurn{Model: "offline", Invocation: identity.RequestID}
			prompt := identity.RequestID + strings.Repeat("å", 300000)
			result, err := c.run(t.Context(), req, identity, turn, freshWorkflowCursor(prompt), nil, nil)
			if err != nil || result.Text == nil || !strings.HasPrefix(*result.Text, "Received: "+identity.RequestID+"å") {
				t.Fatalf("crossed streams: %v", err)
			}
			if _, err = c.run(t.Context(), req, identity, turn, freshWorkflowCursor(prompt), nil, nil); err == nil {
				t.Fatal("second execution of one admission")
			}
		})
	}
}

func TestManagedPreflightRejectsInvalidSuffixBeforeEdit(t *testing.T) {
	var c ManagedClient
	event := managedEvent{Turn: 1, Calls: []managedAction{
		{ID: "s:1:0", Name: "edit", Arguments: []byte(`{"operation":"create","path":"out","old_text":"","new_text":"one"}`)},
		{ID: "s:1:1", Name: "read", Arguments: []byte(`{"path":"../outside"}`)},
	}}
	cursor := freshWorkflowCursor("test")
	err := c.settleBatch(t.Context(), "s", []workflowTool{workflowEditOffer(), workflowReadOffer()}, &event, &cursor, func(context.Context, workflowCall) (string, bool, error) {
		t.Fatal("invalid batch ran a tool")
		return "", false, nil
	}, nil)
	if err == nil {
		t.Fatal("expected invalid path")
	}
}

func TestManagedResumeUsesSavedEditOnlyOnce(t *testing.T) {
	c := managedTestClient(t, "offline")
	req := provider.ExecuteRequest{Agent: "builder"}
	identity := providerexecution.RequestIdentity{RequestID: "first", SessionID: "original", InstanceID: "test"}
	turn := workflowTurn{Model: "offline", Invocation: "first", Tools: []workflowTool{workflowEditOffer()}}
	count := 0
	run := func(context.Context, workflowCall) (string, bool, error) {
		count++
		return "applied", false, nil
	}
	j := &managedStopJournal{}
	prompt := `:tools [{"name":"edit","arguments":{"operation":"create","path":"file","old_text":"","new_text":"one"}}]`
	_, err := c.run(t.Context(), req, identity, turn, freshWorkflowCursor(prompt), run, j)
	if err != context.Canceled || count != 1 || j.cursor.checkpoint == "" {
		t.Fatalf("no checkpoint: %v", err)
	}
	cursor := j.cursor
	cursor.history.messages = append(cursor.history.messages, workflowMessage{Kind: "request", Text: "continue", Sequence: 4})
	identity.RequestID = "next"
	turn.Invocation = "next"
	result, err := c.run(t.Context(), req, identity, turn, cursor, run, nil)
	if err != nil || result.Kind != "reply" || count != 1 {
		t.Fatalf("resume: %v effects=%d", err, count)
	}
	identity.RequestID = "duplicate"
	if _, err = c.run(t.Context(), req, identity, turn, cursor, run, nil); err == nil || count != 1 {
		t.Fatal("reused checkpoint")
	}
}

type managedStopJournal struct{ cursor workflowCursor }

func (*managedStopJournal) begin(context.Context, int) error { return nil }
func (j *managedStopJournal) complete(_ context.Context, _ int, cursor workflowCursor) error {
	j.cursor = cursor
	return context.Canceled
}
