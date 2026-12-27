package orchestration

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
	"kingdom/internal/providers/rexy/rexytest"
	"kingdom/internal/state"
	"kingdom/internal/testutil/attemptcancel"
)

func TestNativeRexyStartupReplaysDurableHandoffWithoutAdapter(t *testing.T) {
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 2, 0, time.UTC) }
	executor := rexy.NewWorkflowExecutor(rexytest.Binary(t), "fixture-workflow-builder", providerrequest.NewAuthority(h.db, h.loop.now), nil)
	invocation, request := prepareRexyRestartInvocation(t, h, executor, 1)
	if err := os.WriteFile(filepath.Join(request.WorkspacePath, "fixture.txt"), []byte("Fixture workspace contents.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	response, err := executor.Execute(ctx, request)
	if err != nil {
		t.Fatalf("execute native Rexy: %v", err)
	}
	job := h.runningHandoffJob(t, invocation, 1)
	job.run.BackendEngine = "rexy"
	applyExecuteResponseToAsyncResult(&job, response, nil)
	job.outcome = normalizeExecutionOutcome(job.outcome, nil)
	if err := h.loop.markProviderTerminalHandoffPending(ctx, job); err != nil {
		t.Fatalf("mark native Rexy handoff pending: %v", err)
	}
	persistHandoffFileOnlyFromJob(t, h, job, "2026-03-01T12:00:02Z")
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:00:03Z' WHERE attempt_id = ?`, invocation.AttemptID)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }

	replayStartupHandoffsThroughMaintenance(t, h)
	assertRexyRestartSettlement(t, h, invocation, executionstore.ProviderCompletionOutcomeSuccess)
	if pending := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_terminal_handoffs`); pending != 0 {
		t.Fatalf("settled handoff still pending: %d rows", pending)
	}
}

func TestNativeRexyResumeUsesSettledTurnAndWorkspace(t *testing.T) {
	h, executor, source, request := settleRexyRestartSource(t)
	target, request := prepareRexyRestartTarget(t, h, executor, source, request, []string{"read", "edit"})
	completeRexyRestartTarget(t, h, executor, target, request)
}

func TestNativeRexyResumeRejectsChangedToolOffers(t *testing.T) {
	h, executor, source, request := settleRexyRestartSource(t)
	target, request := prepareRexyRestartTarget(t, h, executor, source, request, []string{"read"})
	assertRexyResumeRejected(t, h, executor, target, request, "original model and tool configuration")
}

func TestNativeRexyResumeRejectsChangedSystemPrompt(t *testing.T) {
	h, executor, source, request := settleRexyRestartSource(t)
	target, request := prepareRexyRestartTarget(t, h, executor, source, request, []string{"read", "edit"})
	request.System = "Changed system instructions."
	assertRexyResumeRejected(t, h, executor, target, request, "original model and tool configuration")
}

func TestNativeRexyResumeRejectsMismatchedCheckpoint(t *testing.T) {
	h, executor, source, request := settleRexyRestartSource(t)
	target, request := prepareRexyRestartTarget(t, h, executor, source, request, []string{"read", "edit"})
	request.ResumeFrom.Checkpoint.MessagesSHA256 = strings.Repeat("0", 64)
	assertRexyResumeRejected(t, h, executor, target, request, "transcript does not match the checkpoint")
}

func TestNativeRexyResumeRejectsChangedModel(t *testing.T) {
	h, executor, source, request := settleRexyRestartSource(t)
	target, request := prepareRexyRestartTarget(t, h, executor, source, request, []string{"read", "edit"})
	const changedModel = "different-fixture-model"
	changed := rexy.NewWorkflowExecutor(rexytest.Binary(t), changedModel, providerrequest.NewAuthority(h.db, h.loop.now), nil)
	request.Model = "openai/" + changedModel
	assertRexyResumeRejected(t, h, changed, target, request, "original model and tool configuration")
}

func TestNativeRexyResumeRejectsUnselectedCheckpoint(t *testing.T) {
	h, executor, source, request := settleRexyRestartSource(t)
	target, request := prepareRexyRestartTarget(t, h, executor, source, request, []string{"read", "edit"})
	// Retain the caller's exact checkpoint, but make the durable target a retry
	// that did not select it. Sharing a conversation does not authorize resume.
	mustExec(t, h.db, `DELETE FROM node_attempt_recoveries WHERE target_node_run_id=?`, target.NodeRunID)
	mustExec(t, h.db, `INSERT INTO node_attempt_recoveries(target_node_run_id,run_id,node_id,source_attempt_id,source_node_run_id,trigger,reason_code,scheduled_at)
		VALUES (?,?,'implementation',?,?,'operator_retry','manual_retry_requested',?)`, target.NodeRunID, target.RunID, source.AttemptID, source.NodeRunID, terminalHandoffFixtureNow)
	assertRexyResumeRejected(t, h, executor, target, request, "did not select this source checkpoint")
}

func assertRexyResumeRejected(t *testing.T, h terminalHandoffHarness, executor *rexy.WorkflowExecutor, target executionstore.ProviderInvocation, request provider.ExecuteRequest, reason string) {
	t.Helper()
	response, err := executor.Execute(t.Context(), request)
	t.Cleanup(func() { _ = response.StreamObservation.ReleaseContent() })
	if !response.StreamObservation.MeaningfulProgress {
		t.Fatal("failed resume can trigger a fresh automatic retry of the original work")
	}
	if err == nil || !strings.Contains(err.Error(), reason) {
		t.Fatalf("expected Rexy to reject continuation with %q, got %v", reason, err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(*) FROM rexy_workflow_boundaries b
		JOIN provider_requests r ON r.binding_id=b.binding_id WHERE r.run_invocation_id=?`, target.ProviderInvocationID); count != 0 {
		t.Fatalf("rejected continuation accepted %d model turn boundaries", count)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_tool_grants g
		JOIN provider_requests r ON r.binding_id=g.binding_id WHERE r.run_invocation_id=?`, target.ProviderInvocationID); count != 0 {
		t.Fatalf("rejected continuation admitted %d tool grants", count)
	}
}

func settleRexyRestartSource(t *testing.T) (terminalHandoffHarness, *rexy.WorkflowExecutor, executionstore.ProviderInvocation, provider.ExecuteRequest) {
	t.Helper()
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	ctx := context.Background()
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 2, 0, time.UTC) }
	binary := rexytest.Binary(t)
	authority := providerrequest.NewAuthority(h.db, h.loop.now)
	executor := rexy.NewWorkflowExecutor(binary, "fixture-workflow-builder", authority, nil)
	source, request := prepareRexyRestartInvocation(t, h, executor, 1)
	request.OpenPrompt = func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("dispatch run using the Rexy resume fixture")), nil
	}
	if err := os.WriteFile(filepath.Join(request.WorkspacePath, "fixture.txt"), []byte("Fixture workspace contents.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.fsStore.UpdateExecutionTargetState(ctx, source.RunID, "attempt_dirty", h.baselineSnapshotID, "", terminalHandoffFixtureNow); err != nil {
		t.Fatal(err)
	}
	response, runErr := executor.Execute(ctx, request)
	if runErr == nil {
		t.Fatal("source unexpectedly finished after the fixture's second turn")
	}
	job := h.runningHandoffJob(t, source, 1)
	job.run.BackendEngine = "rexy"
	job.workspacePath = request.WorkspacePath
	job.baseSnapshotID = h.baselineSnapshotID
	job.delegator = job.attempt.AgentID
	job.sessionID = source.LogicalSessionID
	h.loop.mailbox = state.NewMailboxStore(h.db, h.loop.schemas)
	applyExecuteResponseToAsyncResult(&job, response, runErr)
	job.err = runErr
	job.outcome = normalizeExecutionOutcome(job.outcome, runErr)
	if err := h.loop.markProviderTerminalHandoffPending(ctx, job); err != nil {
		t.Fatal(err)
	}
	persistHandoffFileOnlyFromJob(t, h, job, "2026-03-01T12:00:02Z")
	if _, found, err := h.fsStore.ReadProviderTerminalHandoff(source.ProviderInvocationID); err != nil || !found {
		t.Fatalf("source handoff file: found=%t err=%v", found, err)
	}
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:00:03Z' WHERE attempt_id = ?`, source.AttemptID)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }
	resumed := rexy.NewWorkflowExecutor(binary, "fixture-workflow-builder", providerrequest.NewAuthority(h.db, h.loop.now), nil)
	h.loop.rexyWorkflow = resumed
	replayStartupHandoffsThroughMaintenance(t, h)
	assertRexyRestartSettlement(t, h, source, executionstore.ProviderCompletionOutcomeFailed)
	if projected, err := h.loop.drainExecutionOutbox(ctx); err != nil || projected != 1 {
		t.Fatalf("project source completion: projected=%d err=%v", projected, err)
	}
	checkpoint, err := state.LoadAttemptResumeCheckpoint(ctx, h.db, source.AttemptID)
	if err != nil || checkpoint.UnavailableReason != "" || checkpoint.WorkspaceSnapshotID == "" {
		attempt, _, _ := h.store.GetAttempt(ctx, source.AttemptID)
		t.Fatalf("source checkpoint: %#v err=%v, attempt state=%s, provider failure=%v", checkpoint, err, attempt.State, runErr)
	}
	if _, err := os.Stat(filepath.Join(request.WorkspacePath, "fixture.txt")); !os.IsNotExist(err) {
		t.Fatalf("failed source did not restore the trusted base: %v", err)
	}
	return h, resumed, source, request
}

func prepareRexyRestartTarget(t *testing.T, h terminalHandoffHarness, executor *rexy.WorkflowExecutor, source executionstore.ProviderInvocation, request provider.ExecuteRequest, offers []string) (executionstore.ProviderInvocation, provider.ExecuteRequest) {
	t.Helper()
	ctx := context.Background()
	request.ForceNewSession = false
	request.OpenPrompt = nil
	request.OpenContinuationPrompt = func(context.Context) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("Continue from the Rexy checkpoint.")), nil
	}
	target := h.addInvocationInSession(t, 2, source.LogicalSessionID, func(claim executionstore.AttemptExecution, invocationID string) provider.Prepared {
		mustExec(t, h.db, `INSERT INTO node_attempt_recoveries(target_node_run_id,run_id,node_id,source_attempt_id,source_node_run_id,trigger,reason_code,scheduled_at,checkpoint_source_attempt_id)
			VALUES (?,?,'implementation',?,?,'operator_resume','manual_resume_requested',?,?)`, claim.NodeRunID, source.RunID, source.AttemptID, source.NodeRunID, terminalHandoffFixtureNow, source.AttemptID)
		input, err := h.loop.loadDispatchResume(ctx, claim.NodeRunID)
		if err != nil || input == nil {
			t.Fatalf("load selected checkpoint: %v", err)
		}
		run := runSnapshot{RunID: source.RunID, BackendEngine: "rexy", PublishMode: PublishModeDirect}
		node := nodeDefinition{NodeID: "implementation", RequiredRole: "builder", NodeClass: workflow.NodeClassDelegatedExecution}
		attempt := nodeAttempt{NodeRunID: claim.NodeRunID, LeaseOwner: claim.LeaseOwner, LeaseVersion: claim.LeaseVersion}
		workspace, err := h.loop.prepareNodeWorkspace(ctx, run, node, attempt, claim.AttemptID)
		if err != nil {
			t.Fatalf("seed resume workspace: %v", err)
		}
		request.WorkspacePath = workspace.WorkspacePath
		request.ResumeFrom = sessionResumeRequest(input)
		request.AttemptID, request.InvocationID = claim.AttemptID, invocationID
		access, err := provider.NewWorkspaceAccess(request, workflow.NodeClassDelegatedExecution, offers)
		if err != nil {
			t.Fatal(err)
		}
		request.WorkspaceAccess = access
		prepared, err := executor.Prepare(ctx, request)
		if err != nil {
			t.Fatal(err)
		}
		return prepared
	})
	return target, request
}

func completeRexyRestartTarget(t *testing.T, h terminalHandoffHarness, executor *rexy.WorkflowExecutor, target executionstore.ProviderInvocation, request provider.ExecuteRequest) {
	t.Helper()
	ctx := t.Context()
	job := h.runningHandoffJob(t, target, 2)
	job.run.BackendEngine = "rexy"
	job.run.PublishMode = PublishModeDirect
	job.sessionID = target.LogicalSessionID
	response, err := executor.Execute(ctx, request)
	if err != nil {
		t.Fatalf("continue Rexy from settled checkpoint: %v", err)
	}
	applyExecuteResponseToAsyncResult(&job, response, nil)
	job.outcome = normalizeExecutionOutcome(job.outcome, nil)
	if err := h.loop.markProviderTerminalHandoffPending(ctx, job); err != nil {
		t.Fatal(err)
	}
	persistHandoffFileOnlyFromJob(t, h, job, "2026-03-01T12:00:02Z")
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:00:03Z' WHERE attempt_id = ?`, target.AttemptID)
	replayStartupHandoffsThroughMaintenance(t, h)
	assertRexyRestartSettlement(t, h, target, executionstore.ProviderCompletionOutcomeSuccess)
}

func TestNativeRexyStartupCancellationPreservesUnreceiptedEdit(t *testing.T) {
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	authority := providerrequest.NewAuthority(h.db, h.loop.now)
	executor := rexy.NewWorkflowExecutor("unused", "fixture-workflow-builder", authority, nil)
	blocked, _ := prepareRexyRestartInvocation(t, h, executor, 1)
	recoverable, _ := prepareRexyRestartInvocation(t, h, executor, 2)
	ctx := context.Background()
	for _, invocation := range []executionstore.ProviderInvocation{blocked, recoverable} {
		binding := issueRexyRestartDispatch(t, h, authority, invocation)
		call := providerrequest.NativeCall{
			Identity: binding.Identity, MessageID: "msg_edit", CallID: "call_edit", Tool: "edit",
			Input: []byte(`{"path":"fixture.txt","operation":"create","text":"fixture"}`),
		}
		if invocation.AttemptID == blocked.AttemptID {
			if grant, err := authority.AdmitNative(ctx, call); err != nil || !grant.Execute {
				t.Fatalf("admit edit before worker loss: grant=%#v err=%v", grant, err)
			}
		}
		attemptcancel.Queue(t, h.db, attemptcancel.Request{
			ID: "cancel_" + invocation.AttemptID, AttemptID: invocation.AttemptID, ReasonCode: "run_terminalized", At: terminalHandoffFixtureNow,
		})
		call.CallID = "call_after_cancel"
		if _, err := authority.AdmitNative(ctx, call); err == nil || !strings.Contains(err.Error(), "admission is closed") {
			t.Fatalf("cancel did not fence the next edit: %v", err)
		}
	}

	replayStartupHandoffsThroughMaintenance(t, h)
	assertRexyRestartSettlement(t, h, recoverable, executionstore.ProviderCompletionOutcomeCancelled)
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, blocked.ProviderInvocationID); err != nil || found {
		t.Fatalf("unreceipted edit was settled: found=%t err=%v", found, err)
	}
	if quiescent, err := h.store.AttemptCommandGuardiansQuiescent(ctx, blocked.AttemptID); err != nil || quiescent {
		t.Fatalf("unreceipted edit released its attempt: quiescent=%t err=%v", quiescent, err)
	}
	if executed := h.requests.executions(blocked.ProviderInvocationID); executed != 0 {
		t.Fatalf("blocked request fell back to OpenCode %d times", executed)
	}
}

func TestNativeRexyIncompleteTurnInvalidatesPriorBoundary(t *testing.T) {
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	authority := providerrequest.NewAuthority(h.db, h.loop.now)
	executor := rexy.NewWorkflowExecutor("unused", "fixture-workflow-builder", authority, nil)
	invocation, _ := prepareRexyRestartInvocation(t, h, executor, 1)
	binding := issueRexyRestartDispatch(t, h, authority, invocation)
	ctx := t.Context()
	if err := authority.BeginRexyTurn(ctx, binding.Identity, 1); err != nil {
		t.Fatal(err)
	}
	if err := authority.CompleteRexyTurn(ctx, binding.Identity, 1, []byte(`{"turn":1}`)); err != nil {
		t.Fatal(err)
	}
	if err := authority.BeginRexyTurn(ctx, binding.Identity, 2); err != nil {
		t.Fatal(err)
	}
	grant, err := authority.AdmitNative(ctx, providerrequest.NativeCall{
		Identity: binding.Identity, MessageID: "msg_edit", CallID: "call_edit", Tool: "edit",
		Input: []byte(`{"path":"fixture.txt","operation":"create","text":"unconfirmed"}`),
	})
	if err != nil || !grant.Execute {
		t.Fatalf("admit edit: grant=%#v err=%v", grant, err)
	}
	if err := authority.CompleteRexyTurn(ctx, binding.Identity, 2, []byte(`{"turn":2}`)); !errors.Is(err, providerrequest.ErrResourcesOpen) {
		t.Fatalf("record incomplete turn: %v", err)
	}
	var index int
	var transcript []byte
	err = h.db.QueryRow(`SELECT turn_index, transcript FROM rexy_workflow_boundaries WHERE binding_id=?`, binding.ID).Scan(&index, &transcript)
	if err != nil || index != 2 || transcript != nil {
		t.Fatalf("incomplete durable turn: index=%d transcript=%s err=%v", index, transcript, err)
	}
}

func TestNativeRexyStaleAttemptKeepsUnreceiptedEditFenced(t *testing.T) {
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	authority := providerrequest.NewAuthority(h.db, h.loop.now)
	executor := rexy.NewWorkflowExecutor("unused", "fixture-workflow-builder", authority, nil)
	invocation, request := prepareRexyRestartInvocation(t, h, executor, 1)
	binding := issueRexyRestartDispatch(t, h, authority, invocation)
	ctx := context.Background()
	grant, err := authority.AdmitNative(ctx, providerrequest.NativeCall{
		Identity: binding.Identity, MessageID: "msg_edit", CallID: "call_edit", Tool: "edit",
		Input: []byte(`{"path":"fixture.txt","operation":"create","text":"unconfirmed"}`),
	})
	if err != nil || !grant.Execute {
		t.Fatalf("admit edit before worker loss: grant=%#v err=%v", grant, err)
	}
	file := filepath.Join(request.WorkspacePath, "fixture.txt")
	if err := os.WriteFile(file, []byte("unconfirmed"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := h.fsStore.UpdateExecutionTargetState(ctx, invocation.RunID, "attempt_dirty", h.baselineSnapshotID, invocation.AttemptID, terminalHandoffFixtureNow); err != nil {
		t.Fatal(err)
	}
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:02:00Z' WHERE attempt_id = ?`, invocation.AttemptID)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }

	replayStartupHandoffsThroughMaintenance(t, h)
	reconciler := state.NewReconciler(h.db, state.NewSessionManager(h.db, state.NewSessionLifecycleMetrics()), staleRetryChainPlanner{}, h.loop.schemas)
	result, err := reconciler.Reconcile(ctx, state.ReconcileRequest{Now: h.loop.now().Format(time.RFC3339Nano)})
	if err != nil || len(result.BlockedAttempts) != 1 || result.AttemptsReassigned != 0 {
		t.Fatalf("unmarked lost worker was not left blocked: result=%+v err=%v", result, err)
	}
	if content, err := os.ReadFile(file); err != nil || string(content) != "unconfirmed" {
		t.Fatalf("reconciliation overwrote an uncertain effect: content=%q err=%v", content, err)
	}
	if replacements := countTestRows(t, h.db, `SELECT COUNT(*) FROM node_runs WHERE handoff_source_attempt_id=?`, invocation.AttemptID); replacements != 0 {
		t.Fatalf("reconciliation created %d replacements for an uncertain effect", replacements)
	}
}

func TestNativeRexyStaleAttemptWithNoEffectsPermitsReplacement(t *testing.T) {
	h := newOwnedTerminalHandoffHarness(t, "rexy")
	authority := providerrequest.NewAuthority(h.db, h.loop.now)
	executor := rexy.NewWorkflowExecutor("unused", "fixture-workflow-builder", authority, nil)
	invocation, _ := prepareRexyRestartInvocation(t, h, executor, 1)
	issueRexyRestartDispatch(t, h, authority, invocation)
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:02:00Z' WHERE attempt_id = ?`, invocation.AttemptID)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }

	replayStartupHandoffsThroughMaintenance(t, h)
	ctx := t.Context()
	reconciler := state.NewReconciler(h.db, state.NewSessionManager(h.db, state.NewSessionLifecycleMetrics()), staleRetryChainPlanner{}, h.loop.schemas)
	result, err := reconciler.Reconcile(ctx, state.ReconcileRequest{Now: h.loop.now().Format(time.RFC3339Nano)})
	if err != nil || len(result.BlockedAttempts) != 0 || result.AttemptsReassigned != 1 {
		t.Fatalf("reconcile lost worker without effects: result=%+v err=%v", result, err)
	}
	if replacements := countTestRows(t, h.db, `SELECT COUNT(*) FROM node_runs WHERE handoff_source_attempt_id=?`, invocation.AttemptID); replacements != 1 {
		t.Fatalf("reconciliation created %d replacement attempts, want 1", replacements)
	}
	owner := providerrequest.Owner{Kind: providerrequest.OwnerRun, InvocationID: invocation.ProviderInvocationID}
	if err := providerrequest.RequireDisposedTx(ctx, h.db, owner); err != nil {
		t.Fatalf("replacement did not durably dispose the old Rexy request: %v", err)
	}
}

func prepareRexyRestartInvocation(t *testing.T, h terminalHandoffHarness, executor *rexy.WorkflowExecutor, index int) (executionstore.ProviderInvocation, provider.ExecuteRequest) {
	t.Helper()
	request := provider.ExecuteRequest{
		ForceNewSession: true, Model: "openai/fixture-workflow-builder", Agent: "builder", System: "Fixture workflow instructions.",
		WorkspacePath: h.fsStore.RunTargetRoot("run_terminal_handoff"),
		OpenPrompt: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("dispatch run using the fixture")), nil
		},
	}
	invocation := h.addInvocationWithProvider(t, index, func(attemptID, invocationID string) provider.Prepared {
		request.AttemptID, request.InvocationID = attemptID, invocationID
		access, err := provider.NewWorkspaceAccess(request, workflow.NodeClassDelegatedExecution, []string{"read", "edit"})
		if err != nil {
			t.Fatal(err)
		}
		request.WorkspaceAccess = access
		prepared, err := executor.Prepare(context.Background(), request)
		if err != nil {
			t.Fatalf("prepare native Rexy request: %v", err)
		}
		return prepared
	})
	return invocation, request
}

func issueRexyRestartDispatch(t *testing.T, h terminalHandoffHarness, authority *providerrequest.Authority, invocation executionstore.ProviderInvocation) providerrequest.Binding {
	t.Helper()
	ctx := context.Background()
	binding, found, err := providerrequest.ForOwner(ctx, h.db, providerrequest.Owner{Kind: providerrequest.OwnerRun, InvocationID: invocation.ProviderInvocationID})
	if err != nil || !found || binding.Identity.InstanceID != rexy.WorkflowInstanceID {
		t.Fatalf("load native Rexy binding: found=%t instance=%q err=%v", found, binding.Identity.InstanceID, err)
	}
	if _, err := authority.IssueWorkflowDispatch(ctx, binding.Identity, invocation.AttemptID, "rexy", "builder", workflow.NodeClassDelegatedExecution); err != nil {
		t.Fatalf("issue native Rexy dispatch: %v", err)
	}
	return binding
}

func assertRexyRestartSettlement(t *testing.T, h terminalHandoffHarness, invocation executionstore.ProviderInvocation, want executionstore.ProviderCompletionOutcome) {
	t.Helper()
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != want {
		t.Fatalf("recover Rexy settlement: want=%s found=%t settlement=%#v err=%v", want, found, settlement, err)
	}
	if executed := h.requests.executions(invocation.ProviderInvocationID); executed != 0 {
		t.Fatalf("Rexy request fell back to OpenCode %d times", executed)
	}
}
