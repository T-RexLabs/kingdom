package orchestration

import (
	"context"
	"io"
	"strings"

	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/providerrequest"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/providers/provider"
	"kingdom/internal/providers/rexy"
	"kingdom/internal/state"
	"kingdom/internal/testutil/testdb"
)

func TestRexyAdvisorRestartDoesNotFallBack(t *testing.T) {
	const runID = "run_advisor_restart"
	const nodeID = "architecture_consultation"
	const nodeRunID = "nr_advisor_restart"
	const attemptID = runID + ":" + nodeID + ":1"
	const invocationID = "pinv_advisor_restart"
	const model = "fixture-advisor"
	const role = "architecture-advisor"
	const startedAt = "2026-03-01T12:00:00Z"

	ctx := t.Context()
	db := testdb.Open(t)
	seedReadyDispatchNodeRun(t, db, readyDispatchNodeRunSeed{
		RunID: runID, WorkOrderID: "order_advisor_restart", WorkflowID: "wf_advisor_restart",
		NodeRunID: nodeRunID, NodeID: nodeID, NodeClass: workflow.NodeClassAdvisorConsultation,
		RequiredRole: role, AgentID: "agent_advisor", RoleIDs: []string{role, "coordinator"},
		ExtraAgents:      []readyDispatchAgentSeed{{AgentID: "agent_coordinator", RoleID: "coordinator"}},
		RexyAdvisorModel: model,
	})
	mustExec(t, db, `UPDATE node_runs SET node_status = 'starting' WHERE node_run_id = 'nr_advisor_restart'`)
	store := executionstore.New(db)
	if err := store.EnqueueAttempt(ctx, executionstore.EnqueueAttemptRequest{
		AttemptID: attemptID, RunID: runID, NodeRunID: nodeRunID,
		ExecutionMode: executionstore.ExecutionModeProviderBacked, CompletionMode: executionstore.ProviderCompletionModeServerResponse,
		SessionRef: "session_advisor_restart", ProviderTimeoutMillis: 60000, CreatedAt: startedAt,
	}); err != nil {
		t.Fatal(err)
	}
	claim, acquired, err := store.ClaimQueuedProviderAttempt(ctx, executionstore.ClaimQueuedProviderAttemptRequest{
		AttemptID: attemptID, LeaseOwner: "old-worker", LeaseUntil: "2099-03-01T12:10:00Z", ClaimedAt: startedAt,
	})
	if err != nil || !acquired {
		t.Fatalf("claim old attempt: acquired=%t, err=%v", acquired, err)
	}
	authority := providerrequest.NewAuthority(db, nil)
	advisor := rexy.NewArchitectureAdvisor("", model, authority)
	prepared, err := advisor.Prepare(ctx, provider.ExecuteRequest{
		AttemptID: attemptID, InvocationID: invocationID, Agent: role, Model: model,
		WorkspacePath: t.TempDir(), ForceNewSession: true,
		OpenPrompt: func(context.Context) (io.ReadCloser, error) {
			return io.NopCloser(strings.NewReader("Consult on the architecture.")), nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.ActivateProviderInvocation(ctx, executionstore.ActivateProviderInvocationRequest{
		AttemptID: attemptID, RunID: runID, NodeRunID: nodeRunID,
		LogicalSessionID: "session_advisor_restart", ProviderSessionID: prepared.ProviderSessionID,
		ProviderInvocationID: invocationID, RequestIdentity: prepared.Identity,
		CompletionMode:     executionstore.ProviderCompletionModeServerResponse,
		ExpectedLeaseOwner: claim.LeaseOwner, ExpectedLeaseVersion: claim.LeaseVersion,
		IssuedAt: startedAt, CreatedAt: startedAt, OpenedAt: startedAt,
	}); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE attempt_executions SET state = 'starting' WHERE attempt_id = 'run_advisor_restart:architecture_consultation:1'`)
	// The old worker issued the request but left no terminal observation.
	if err := authority.IssueDispatch(ctx, prepared.Identity); err != nil {
		t.Fatal(err)
	}

	openCode := &sequenceExecutionAdapter{outputs: []string{"Unexpected fallback."}}
	rt, err := newMemoryRuntime(t, Config{
		DB: db, Provider: fixtureProvider(db, openCode), Paths: DefaultBootstrapPaths(repoRoot(t)), YoloOutputRoot: t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	loop := rt.orchestrator
	if _, err := loop.executionStore.ExpireProviderExecutionLeases(ctx, startedAt); err != nil {
		t.Fatal(err)
	}
	if err := loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatal(err)
	}
	settlement, found, err := loop.executionStore.GetProviderCompletionSettlementByInvocation(ctx, invocationID)
	if err != nil || !found || settlement.FailureReasonCode != state.ReasonCodeRuntimeInterrupted || settlement.FinalTextRef != nil {
		t.Fatalf("settlement found=%t, value=%#v, err=%v", found, settlement, err)
	}
	if err := rt.drainExecutionOutboxUntilIdle(ctx); err != nil {
		t.Fatal(err)
	}
	var trigger string
	if err := db.QueryRow(`SELECT trigger FROM node_attempt_recoveries WHERE source_attempt_id = ?`, attemptID).Scan(&trigger); err != nil {
		t.Fatal(err)
	}
	if trigger != state.RecoveryTriggerRestartRerun {
		t.Fatalf("recovery trigger=%q, want fresh rerun", trigger)
	}
	if err := loop.Tick(ctx); err != nil {
		t.Fatal(err)
	}
	awaitPreparationDrain(t, loop)
	var status string
	if err := db.QueryRow(`SELECT node_status FROM node_runs WHERE run_id = ? AND node_id = ? AND attempt = 2`, runID, nodeID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || openCode.callsCount() != 0 {
		t.Fatalf("without Rexy configuration: rerun=%q, OpenCode calls=%d", status, openCode.callsCount())
	}
}
