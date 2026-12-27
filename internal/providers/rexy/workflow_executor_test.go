package rexy

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/provider"
	"kingdom/internal/testutil/testdb"
)

func boundWorkflowExecutor(t *testing.T, engine string) (*sql.DB, *WorkflowExecutor, provider.ExecuteRequest) {
	t.Helper()
	return configureBoundWorkflowExecutor(t, engine, nil)
}

func configureBoundWorkflowExecutor(t *testing.T, engine string, configure func(*WorkflowExecutor, *provider.ExecuteRequest)) (*sql.DB, *WorkflowExecutor, provider.ExecuteRequest) {
	t.Helper()
	db := testdb.Open(t)
	now := time.Date(2026, 10, 18, 10, 0, 0, 0, time.UTC)
	stamp := now.Format(time.RFC3339Nano)
	expires := now.Add(time.Hour).Format(time.RFC3339Nano)
	exec := func(statement string, args ...any) {
		t.Helper()
		if _, err := db.Exec(statement, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO roles(role_id,display_name,can_spawn,created_at) VALUES('builder','Builder',0,?)`, stamp)
	exec(`INSERT INTO agents(agent_id,role_id,status,spawn_depth,created_at,updated_at) VALUES('agent','builder','busy',0,?,?)`, stamp, stamp)
	exec(`INSERT INTO work_orders(work_order_id,work_order_title,work_order_text,metadata_json,created_at) VALUES('work','Work','Work','{}',?)`, stamp)
	exec(`INSERT INTO workflow_definitions(workflow_definition_id,workflow_name,workflow_version,definition_json,created_at) VALUES('workflow','workflow','1','{}',?)`, stamp)
	exec(`INSERT INTO workflow_nodes(workflow_node_id,workflow_definition_id,node_id,required_role,node_class,created_at) VALUES('definition-node','workflow','build','builder','delegated_execution',?)`, stamp)
	exec(`INSERT INTO workflow_runs(run_id,work_order_id,workflow_definition_id,run_status,plan_state,created_at,updated_at,backend_engine) VALUES('run','work','workflow','running','approved',?,?,?)`, stamp, stamp, engine)
	exec(`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id) VALUES('node','run','build',1,1,'running','builder','agent')`)

	authority := providerrequest.NewAuthority(db, func() time.Time { return now })
	executor := NewWorkflowExecutor("unused", "fixture-model", authority, func(_ context.Context, req provider.ExecuteRequest, tool, path string) error {
		if req.Agent != "builder" || tool != "read" || path != "notes.txt" {
			return errors.New("read policy denied")
		}
		return nil
	})
	req := provider.ExecuteRequest{
		AttemptID: "attempt", InvocationID: "inv", Agent: "builder", Model: "openai/fixture-model",
		ForceNewSession: true, WorkspacePath: t.TempDir(),
		OpenPrompt: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("Read the notes.")), nil
		},
		OnInvocationStarted: func() { t.Error("local model request was reported as durable remote acceptance") },
	}
	if configure != nil {
		configure(executor, &req)
	}
	access, err := provider.NewWorkspaceAccess(req, workflow.NodeClassDelegatedExecution, provider.WorkspaceTools(req.Agent))
	if err != nil {
		t.Fatal(err)
	}
	req.WorkspaceAccess = access
	prepared, err := executor.Prepare(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	exec(`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,completion_mode,lease_owner,lease_version,lease_expires_at,provider_session_id,created_at,updated_at) VALUES('attempt','run','node','running','server_response','worker',1,?,?,?,?)`, expires, prepared.ProviderSessionID, stamp, stamp)
	exec(`INSERT INTO provider_invocations(provider_invocation_id,attempt_id,run_id,node_run_id,logical_session_id,provider_session_id,invocation_state,completion_mode,opened_at,created_at,updated_at) VALUES('inv','attempt','run','node','conversation',?,'open','server_response',?,?,?)`, prepared.ProviderSessionID, stamp, stamp, stamp)
	exec(`UPDATE attempt_executions SET active_provider_invocation_id='inv'`)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	binding := providerrequest.Binding{
		ID: "binding", Identity: prepared.Identity,
		Owner: providerrequest.Owner{Kind: providerrequest.OwnerRun, InvocationID: req.InvocationID},
		Lease: providerrequest.Lease{Owner: "worker", Version: 1},
	}
	if err := providerrequest.BindTx(t.Context(), tx, binding, now); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db, executor, req
}

func readProposal(path string) workflowProposal {
	arguments, _ := json.Marshal(map[string]string{"path": path})
	return workflowProposal{Name: "read", Arguments: arguments}
}

func TestWorkflowExecutorBindsDispatchAndReadReceipt(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	if err := os.WriteFile(filepath.Join(req.WorkspacePath, "notes.txt"), []byte("workspace notes"), 0600); err != nil {
		t.Fatal(err)
	}
	turns := 0
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		if turn.Model != "fixture-model" {
			t.Fatalf("transport got model %q, want raw model name", turn.Model)
		}
		turns++
		if turns == 1 {
			binding, err := providerrequest.Get(t.Context(), db, "binding")
			if err != nil || binding.DispatchIssuedAt == "" || len(turn.Tools) != 4 || turn.Tools[0].Name != "read" || turn.Tools[1].Name != "glob" || turn.Tools[2].Name != "grep" || turn.Tools[3].Name != "edit" {
				t.Fatalf("dispatch or offer missing: binding=%+v tools=%+v err=%v", binding, turn.Tools, err)
			}
			return workflowEvent{Kind: "proposals", Calls: []workflowProposal{readProposal("notes.txt")}}, nil
		}
		var outcome string
		var started bool
		err := db.QueryRow(`SELECT outcome,native_started FROM provider_tool_grants WHERE binding_id='binding' AND call_id='turn-1-call-1'`).Scan(&outcome, &started)
		if err != nil || outcome != "completed" || !started {
			t.Fatalf("result visible before durable receipt: %q, %t, %v", outcome, started, err)
		}
		if len(turn.Messages) != 3 || !strings.Contains(turn.Messages[2].Text, "workspace notes") {
			t.Fatalf("read result not sent back to the model: %+v", turn.Messages)
		}
		answer := "I read the notes."
		return workflowEvent{Kind: "reply", ID: "model-reply", Text: &answer}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	if err != nil {
		t.Fatal(err)
	}
	obs := response.StreamObservation
	t.Cleanup(func() { _ = obs.ReleaseContent() })
	if turns != 2 || response.Outcome.State != "success" || obs.Request == nil || len(obs.Request.Terminal.Tools) != 1 {
		t.Fatalf("unexpected response: turns=%d outcome=%+v request=%+v", turns, response.Outcome, obs.Request)
	}
	if err := providerexecution.RequireRequestTerminalMatch(obs); err != nil {
		t.Fatal(err)
	}
	binding, err := providerrequest.Get(t.Context(), db, "binding")
	if err != nil || binding.AdmissionClosedAt == "" || binding.TerminalReference != nil {
		t.Fatalf("executor must close admission but leave terminal recording to settlement: %+v, %v", binding, err)
	}
	if _, err := executor.Execute(t.Context(), req); !errors.Is(err, providerrequest.ErrDispatchClosed) || turns != 2 {
		t.Fatalf("dispatch replay reached model: turns=%d err=%v", turns, err)
	}
}

func TestWorkflowExecutorRejectsWrongDurableOwner(t *testing.T) {
	for _, scenario := range []struct{ name, engine string }{
		{name: "engine", engine: "opencode"},
		{name: "attempt", engine: "rexy"},
		{name: "role", engine: "rexy"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			db, executor, req := boundWorkflowExecutor(t, scenario.engine)
			switch scenario.name {
			case "attempt":
				req.AttemptID = "wrong-attempt"
			case "role":
				req.Agent = "qa-validator"
			}
			access, err := provider.NewWorkspaceAccess(req, workflow.NodeClassDelegatedExecution, provider.WorkspaceTools(req.Agent))
			if err != nil {
				t.Fatal(err)
			}
			req.WorkspaceAccess = access
			executor.modelTurn = func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
				t.Fatal("wrong owner reached the model")
				return workflowEvent{}, nil
			}
			if _, err := executor.Execute(t.Context(), req); err == nil {
				t.Fatal("workflow with the wrong owner executed")
			}
			binding, err := providerrequest.Get(t.Context(), db, "binding")
			if err != nil || binding.DispatchIssuedAt != "" {
				t.Fatalf("wrong owner acquired dispatch: %+v, %v", binding, err)
			}
		})
	}
}

func TestWorkflowExecutorRejectsReplacedPreparedDirectory(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	// Replace the directory while opening the prompt, after Prepare has checked
	// it but before Execute pins a descriptor for native file access.
	openPrompt := req.OpenPrompt
	req.OpenPrompt = func(ctx context.Context) (io.ReadCloser, error) {
		original := filepath.Join(t.TempDir(), "original")
		if err := os.Rename(req.WorkspacePath, original); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(req.WorkspacePath, 0700); err != nil {
			t.Fatal(err)
		}
		return openPrompt(ctx)
	}
	executor.modelTurn = func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
		t.Fatal("replacement directory reached the model")
		return workflowEvent{}, nil
	}
	if _, err := executor.Execute(t.Context(), req); err == nil || !strings.Contains(err.Error(), "prepared workspace directory has changed") {
		t.Fatalf("execute with replacement directory: %v", err)
	}
	binding, err := providerrequest.Get(t.Context(), db, "binding")
	if err != nil || binding.DispatchIssuedAt != "" {
		t.Fatalf("replacement directory acquired dispatch: %+v, %v", binding, err)
	}
}

func TestWorkflowExecutorRejectsMismatchedCanonicalClass(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	if _, err := db.Exec(`UPDATE workflow_nodes SET node_class='validation_gates' WHERE workflow_node_id='definition-node'`); err != nil {
		t.Fatal(err)
	}
	executor.modelTurn = func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
		t.Fatal("an invalid role and class combination reached the model")
		return workflowEvent{}, nil
	}
	if _, err := executor.Execute(t.Context(), req); err == nil {
		t.Fatal("builder dispatched a validation node")
	}
	binding, err := providerrequest.Get(t.Context(), db, "binding")
	if err != nil || binding.DispatchIssuedAt != "" {
		t.Fatalf("invalid class acquired dispatch: %+v, %v", binding, err)
	}
}

func TestWorkflowExecutorRetainsSettledCallsOnLaterReadFailure(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	if err := os.WriteFile(filepath.Join(req.WorkspacePath, "notes.txt"), []byte("first read"), 0600); err != nil {
		t.Fatal(err)
	}
	executor.authorizePath = func(context.Context, provider.ExecuteRequest, string, string) error { return nil }
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		if len(turn.Messages) != 1 {
			t.Fatal("failed batch continued to the model")
		}
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{readProposal("notes.txt"), readProposal("missing.txt")}}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	obs := response.StreamObservation
	if !errors.Is(err, os.ErrNotExist) || obs.Request == nil || response.Outcome.State != "failed" {
		t.Fatalf("expected settled failure: response=%+v err=%v", response.Outcome, err)
	}
	t.Cleanup(func() { _ = obs.ReleaseContent() })
	if !obs.MeaningfulProgress {
		t.Fatal("partial batch would allow an automatic retry of an admitted effect")
	}
	tools := obs.Request.Terminal.Tools
	if len(tools) != 2 || tools[0].Status != "completed" || tools[1].Status != "error" {
		t.Fatalf("missing evidence from partial batch: %+v", tools)
	}
	var failed int
	if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants WHERE outcome='failed' AND native_started=1`).Scan(&failed); err != nil || failed != 1 {
		t.Fatalf("failed read receipt count=%d, err=%v", failed, err)
	}
}

func TestWorkflowExecutorRejectsUnpinnedModelSelection(t *testing.T) {
	_, executor, req := boundWorkflowExecutor(t, "rexy")
	for _, tc := range []struct{ name, model, variant string }{
		{name: "missing"},
		{name: "unqualified", model: "fixture-model"},
		{name: "different model", model: "openai/other"},
		{name: "effort override", model: "openai/fixture-model", variant: "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			selection := req
			selection.Model, selection.Variant = tc.model, tc.variant
			if _, err := executor.Prepare(t.Context(), selection); err == nil {
				t.Fatal("accepted an unsupported model selection")
			}
		})
	}
}

func TestWorkflowExecutorPolicyDenialCreatesNoGrant(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	executor.modelTurn = func(_ context.Context, turn workflowTurn, _ func(string)) (workflowEvent, error) {
		if len(turn.Messages) != 1 {
			t.Fatal("denied call reached a continuation")
		}
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{readProposal("private.txt")}}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	obs := response.StreamObservation
	if obs.ReleaseContent != nil {
		t.Cleanup(func() { _ = obs.ReleaseContent() })
	}
	if err == nil || obs.Request == nil || len(obs.Request.Terminal.Tools) != 0 {
		t.Fatalf("denial unexpectedly admitted a call: request=%+v err=%v", obs.Request, err)
	}
	var grants int
	if err := db.QueryRow(`SELECT count(*) FROM provider_tool_grants`).Scan(&grants); err != nil || grants != 0 {
		t.Fatalf("denied read grant count=%d, err=%v", grants, err)
	}
}

func TestWorkflowExecutorRejectsDispatchAfterLeaseExpiresDuringPromptOpen(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	openPrompt := req.OpenPrompt
	req.OpenPrompt = func(ctx context.Context) (io.ReadCloser, error) {
		if _, err := db.ExecContext(ctx, `UPDATE attempt_executions SET lease_expires_at='2026-10-18T09:00:00Z' WHERE attempt_id=?`, req.AttemptID); err != nil {
			return nil, err
		}
		return openPrompt(ctx)
	}
	executor.modelTurn = func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
		t.Fatal("expired dispatch reached the model")
		return workflowEvent{}, nil
	}
	if _, err := executor.Execute(t.Context(), req); err == nil || !strings.Contains(err.Error(), "canonical provider lease expired") {
		t.Fatalf("expected the expired dispatch to be rejected, got %v", err)
	}
	binding, err := providerrequest.Get(t.Context(), db, "binding")
	if err != nil || binding.DispatchIssuedAt != "" {
		t.Fatalf("expired dispatch acquired durable issuance: %+v, %v", binding, err)
	}
}

func TestWorkflowExecutorRejectsDispatchAfterCancellationDuringPromptOpen(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	openPrompt := req.OpenPrompt
	req.OpenPrompt = func(ctx context.Context) (io.ReadCloser, error) {
		cancel()
		return openPrompt(ctx)
	}
	executor.modelTurn = func(context.Context, workflowTurn, func(string)) (workflowEvent, error) {
		t.Fatal("cancelled dispatch reached the model")
		return workflowEvent{}, nil
	}
	if _, err := executor.Execute(ctx, req); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected a cancelled dispatch, got %v", err)
	}
	binding, err := providerrequest.Get(t.Context(), db, "binding")
	if err != nil || binding.DispatchIssuedAt != "" {
		t.Fatalf("cancelled dispatch acquired durable issuance: %+v, %v", binding, err)
	}
}

func TestWorkflowExecutorRejectsProposalAfterLeaseExpiry(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	executor.modelTurn = func(ctx context.Context, _ workflowTurn, _ func(string)) (workflowEvent, error) {
		if _, err := db.ExecContext(ctx, `UPDATE attempt_executions SET lease_expires_at='2026-10-18T09:00:00Z' WHERE attempt_id=?`, req.AttemptID); err != nil {
			t.Fatal(err)
		}
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{readProposal("notes.txt")}}, nil
	}
	response, err := executor.Execute(t.Context(), req)
	if response.StreamObservation.ReleaseContent != nil {
		t.Cleanup(func() { _ = response.StreamObservation.ReleaseContent() })
	}
	if err == nil || !strings.Contains(err.Error(), "canonical provider lease expired") {
		t.Fatalf("expected the stale proposal to be rejected, got %v", err)
	}
	binding, err := providerrequest.Get(t.Context(), db, "binding")
	if err != nil || binding.TerminalReference != nil {
		t.Fatalf("worker must leave terminal recording to Kingdom: %+v, %v", binding, err)
	}
	if response.StreamObservation.Request != nil {
		t.Fatal("expired worker projected a terminal observation")
	}
	var boundaries, grants int
	err = db.QueryRow(`SELECT (SELECT COUNT(*) FROM rexy_workflow_boundaries),
		(SELECT COUNT(*) FROM provider_tool_grants)`).Scan(&boundaries, &grants)
	if err != nil || boundaries != 0 || grants != 0 {
		t.Fatalf("stale worker accepted %d boundaries and admitted %d tool grants: %v", boundaries, grants, err)
	}
}

func TestWorkflowExecutorCancelDrainsAndFencesAdmission(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	entered := make(chan struct{})
	executor.modelTurn = func(ctx context.Context, _ workflowTurn, _ func(string)) (workflowEvent, error) {
		close(entered)
		<-ctx.Done()
		// A proposal arriving after cancellation cannot start any local work.
		return workflowEvent{Kind: "proposals", Calls: []workflowProposal{readProposal("notes.txt")}}, nil
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	type result struct {
		response provider.ExecuteResponse
		err      error
	}
	done := make(chan result, 1)
	go func() {
		response, err := executor.Execute(ctx, req)
		done <- result{response, err}
	}()
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal("model did not start before the test deadline")
	}
	if err := executor.Cancel(ctx, req.AttemptID); err != nil {
		t.Fatal(err)
	}
	binding, err := providerrequest.Get(ctx, db, "binding")
	if err != nil || binding.AdmissionClosedAt == "" {
		t.Fatalf("local drain returned before admission was closed: %+v, %v", binding, err)
	}
	finished := <-done
	obs := finished.response.StreamObservation
	if obs.ReleaseContent != nil {
		t.Cleanup(func() { _ = obs.ReleaseContent() })
	}
	if !errors.Is(finished.err, context.Canceled) || !obs.Cancelled || obs.Request == nil || len(obs.Request.Terminal.Tools) != 0 {
		t.Fatalf("late proposal survived cancellation: request=%+v err=%v", obs.Request, finished.err)
	}
}
