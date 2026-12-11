package orchestration

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/runtimefs"
	"kingdom/internal/state"
	"kingdom/internal/testutil"
)

// staleCancellationFixture fences a stale attempt whose request had begun but
// admitted nothing, which Kingdom abandons so the attempt can be replaced. Its
// local worker is still unwinding.
func staleCancellationFixture(t *testing.T) (terminalHandoffHarness, executionstore.ProviderInvocation, *state.Reconciler) {
	t.Helper()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 1, 0, time.UTC) }
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at='2026-03-01T12:02:00Z'`)
	reconciler := state.NewReconciler(h.db, state.NewSessionManager(h.db, state.NewSessionLifecycleMetrics()), staleRetryChainPlanner{}, h.loop.schemas)
	result, err := reconciler.Reconcile(context.Background(), state.ReconcileRequest{Now: "2026-03-01T12:10:00Z"})
	if err != nil || result.AttemptsReassigned != 1 {
		t.Fatalf("fence stale attempt: result=%+v err=%v", result, err)
	}
	h.loop.inflightExec = map[string]struct{}{invocation.AttemptID: {}}
	h.loop.inflightRunIDs = map[string]string{invocation.AttemptID: invocation.RunID}
	return h, invocation, reconciler
}

func assertCancellationHandoff(t *testing.T, h terminalHandoffHarness, attemptID, wantStatus, wantState string) {
	t.Helper()
	var status, handoff string
	if err := h.db.QueryRow(`SELECT status, handoff_state FROM attempt_cancel_outbox WHERE attempt_id=?`, attemptID).Scan(&status, &handoff); err != nil {
		t.Fatal(err)
	}
	if status != wantStatus || handoff != wantState {
		t.Fatalf("cancellation status=%q handoff=%q; want %q %q", status, handoff, wantStatus, wantState)
	}
}

func TestAbandonedRequestCancellationWaitsForWorkerAndResumes(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(fmt.Sprintf("restart=%t", restart), func(t *testing.T) {
			t.Parallel()
			h, invocation, reconciler := staleCancellationFixture(t)
			ctx := context.Background()
			target, err := h.fsStore.GetExecutionTarget(ctx, invocation.RunID)
			if err != nil {
				t.Fatal(err)
			}
			if err := h.fsStore.UpdateExecutionTargetState(ctx, invocation.RunID, "attempt_dirty", target.TrustedSnapshotID, invocation.AttemptID, "2026-03-01T12:01:00Z"); err != nil {
				t.Fatal(err)
			}
			workspaceFile := filepath.Join(target.ExecutionRoot, "README.md")
			if err := os.WriteFile(workspaceFile, []byte("provider worker still cleaning up\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			adapter := &timeoutCancelObserverAdapter{}
			h.requests.respondWith(adapter)
			for range 3 {
				if _, err := h.loop.drainAttemptCancelOutbox(ctx); err != nil {
					t.Fatal(err)
				}
			}
			assertCancellationHandoff(t, h, invocation.AttemptID, "pending", "awaiting_workspace_quiescence")
			if content, err := os.ReadFile(workspaceFile); err != nil || string(content) != "provider worker still cleaning up\n" {
				t.Fatalf("workspace restored before worker drained: content=%q err=%v", content, err)
			}
			var replacementState string
			if err := h.db.QueryRow(`SELECT node_status FROM node_runs WHERE handoff_source_attempt_id=?`, invocation.AttemptID).Scan(&replacementState); err != nil || replacementState != "pending" {
				t.Fatalf("worker released replacement early: state=%q err=%v", replacementState, err)
			}
			h.loop.clearExecutionInflight(invocation.AttemptID)
			if restart {
				runtime := &Runtime{orchestrator: h.loop, reconciler: reconciler}
				runtime.beginStartupRecovery()
				if err := runtime.recoverDurableExecutionState(ctx); err != nil {
					t.Fatal(err)
				}
				if err := runtime.finishStartupRecovery(ctx, false); err != nil {
					t.Fatal(err)
				}
				drainCtx, cancelDrain := context.WithTimeout(ctx, 5*time.Second)
				defer cancelDrain()
				defer runtime.stopMaintenance()
				if err := runtime.drainMaintenance(drainCtx); err != nil {
					t.Fatal(err)
				}
			} else if _, err := h.loop.drainAttemptCancelOutbox(ctx); err != nil {
				t.Fatal(err)
			}
			assertCancellationHandoff(t, h, invocation.AttemptID, "published", "released")
			if content, err := os.ReadFile(workspaceFile); err != nil || string(content) != "trusted baseline\n" {
				t.Fatalf("workspace did not restore after worker drained: content=%q err=%v", content, err)
			}
			if got := adapter.cancelCalls(); got != 0 {
				t.Fatalf("abandoned request needed %d provider stops", got)
			}
		})
	}
}

func TestResponseOnlyCancellationWaitsForWorker(t *testing.T) {
	t.Parallel()
	h, invocation, _ := staleCancellationFixture(t)
	ctx := context.Background()
	mustExec(t, h.db, `UPDATE workflow_nodes SET node_class='advisory_synthesis'`)
	if _, err := h.loop.drainAttemptCancelOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	assertCancellationHandoff(t, h, invocation.AttemptID, "pending", "awaiting_workspace_quiescence")
	h.loop.clearExecutionInflight(invocation.AttemptID)
	if processed, err := h.loop.drainAttemptCancelOutbox(ctx); err != nil || processed != 1 {
		t.Fatalf("release response-only cancellation after worker drain: processed=%d err=%v", processed, err)
	}
	assertCancellationHandoff(t, h, invocation.AttemptID, "published", "released")
}

// The production cancellation scan must reach an eligible row beyond a full
// page of rows waiting on restoration, including when new rows arrive during
// the cycle, and then wrap back to the waiting rows.
func TestCancellationScanAdvancesBeyondWaitingPageAndWraps(t *testing.T) {
	for _, tc := range []struct {
		name               string
		arrivalsDuringScan int
	}{
		{name: "no arrivals"},
		{name: "arrivals beyond one page", arrivalsDuringScan: attemptCancelPassLimit + 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newTerminalHandoffHarness(t)
			// Every row on a page gets a worker, so rows are passed because
			// they wait on restoration, not for lack of capacity.
			h.loop.maintenance.limit = attemptCancelPassLimit
			ctx := context.Background()
			const eligible = "run_terminal_handoff:implementation:1"
			// These attempts already owned a snapshot, but their targets are
			// missing, so each cancellation waits on restoration. The row after
			// the first page belongs to the harness run, whose target exists.
			queueCancellation := func(index int) {
				runID := fmt.Sprintf("run_cancel_batch_%03d", index)
				nodeRunID := fmt.Sprintf("nr_cancel_batch_%03d", index)
				attemptID := fmt.Sprintf("%s:implementation:1", runID)
				if index == attemptCancelPassLimit {
					runID = "run_terminal_handoff"
					attemptID = eligible
				} else {
					mustExec(t, h.db, fmt.Sprintf(`INSERT INTO workflow_runs(run_id,work_order_id,workflow_definition_id,run_status,plan_state,row_version,created_at,updated_at) VALUES(%q,'work_order_terminal_handoff','wfdef_terminal_handoff','cancelled','approved',1,'2026-03-01T12:00:00Z','2026-03-01T12:00:00Z')`, runID))
				}
				mustExec(t, h.db, fmt.Sprintf(`INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id,row_version) VALUES(%q,%q,'implementation',1,1,'cancelled','builder','agent_terminal_handoff',1)`, nodeRunID, runID))
				mustExec(t, h.db, fmt.Sprintf(`INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,execution_mode,completion_mode,base_snapshot_id,created_at,updated_at) VALUES(%q,%q,%q,'committed_cancelled','provider_backed','server_response',%q,'2026-03-01T12:00:00Z','2026-03-01T12:00:00Z')`, attemptID, runID, nodeRunID, h.baselineSnapshotID))
				if err := h.store.QueueAttemptCancel(ctx, executionstore.QueueAttemptCancelRequest{
					CancelOutboxID: fmt.Sprintf("cancel_batch_%03d", index), AttemptID: attemptID, RunID: runID, NodeRunID: nodeRunID,
					ReasonCode: "run_terminalized", RequestedAt: "2026-03-01T12:00:01Z", CreatedAt: "2026-03-01T12:00:01Z",
				}); err != nil {
					t.Fatal(err)
				}
			}
			for index := 0; index <= attemptCancelPassLimit; index++ {
				queueCancellation(index)
			}
			runMaintenanceScan(t, h.loop, h.loop.scheduleAttemptCancellations)
			assertCancellationHandoff(t, h, eligible, "pending", "cancellation_requested")
			// Arrivals beyond the cycle's original end must not postpone the
			// row after the waiting page.
			for index := attemptCancelPassLimit + 1; index <= attemptCancelPassLimit+tc.arrivalsDuringScan; index++ {
				queueCancellation(index)
			}
			runMaintenanceScan(t, h.loop, h.loop.scheduleAttemptCancellations)
			assertCancellationHandoff(t, h, eligible, "published", "released")
			// Once the cycle ends, the scan wraps, so a previously waiting row
			// whose target now exists converges.
			if _, err := h.fsStore.EnsureExecutionTarget(ctx, runtimefs.EnsureExecutionTargetRequest{
				RunID: "run_cancel_batch_000", TargetMode: PublishModeDirect, SourceRoot: h.projectRoot,
				ExecutionRoot: h.fsStore.RunTargetRoot("run_cancel_batch_000"), PublishRoot: h.projectRoot,
				SourceSnapshotID: h.baselineSnapshotID, TrustedSnapshotID: h.baselineSnapshotID, PublishedSnapshotID: h.baselineSnapshotID,
				State: "trusted", CreatedAt: terminalHandoffFixtureNow, UpdatedAt: terminalHandoffFixtureNow,
			}); err != nil {
				t.Fatal(err)
			}
			runMaintenanceScan(t, h.loop, h.loop.scheduleAttemptCancellations)
			assertCancellationHandoff(t, h, "run_cancel_batch_000:implementation:1", "published", "released")
			// Repeated identical waits do not grow publish_attempts.
			var writeCount int
			if err := h.db.QueryRow(`SELECT publish_attempts FROM attempt_cancel_outbox WHERE cancel_outbox_id='cancel_batch_001'`).Scan(&writeCount); err != nil || writeCount != 1 {
				t.Fatalf("unchanged workspace wait rewrote bookkeeping: writes=%d err=%v", writeCount, err)
			}
		})
	}
}

func TestCancellationWaitingStopResumesAfterWorkerDisposal(t *testing.T) {
	for _, phase := range []string{"awaiting_quiescence", "cancellation_dispatched", "stop_retry_dispatched"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			h, invocation, _ := staleCancellationFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
			defer cancel()
			mustExec(t, h.db, fmt.Sprintf(`UPDATE attempt_cancel_outbox SET handoff_state=%q`, phase))
			// Disposal does not release a handoff while the original worker unwinds.
			if admitted, err := h.loop.scheduleAttemptCancellations(ctx); err != nil || admitted != 0 {
				t.Fatalf("worker still active: admitted=%d err=%v", admitted, err)
			}
			assertCancellationHandoff(t, h, invocation.AttemptID, "pending", phase)
			h.loop.clearExecutionInflight(invocation.AttemptID)
			if admitted, err := h.loop.scheduleAttemptCancellations(ctx); err != nil || admitted != 1 {
				t.Fatalf("disposed request cancellation must resume automatically: admitted=%d err=%v", admitted, err)
			}
			if err := h.loop.waitForMaintenance(ctx); err != nil {
				t.Fatal(err)
			}
			assertCancellationHandoff(t, h, invocation.AttemptID, "published", "released")

		})
	}
}

func TestCancellationWaitingStopDoesNotRedispatchStop(t *testing.T) {
	for _, phase := range []string{"awaiting_quiescence", "cancellation_dispatched", "stop_retry_dispatched"} {
		t.Run(phase, func(t *testing.T) {
			t.Parallel()
			h := newTerminalHandoffHarness(t)
			invocation := h.addInvocation(t, 1)
			h.requests.issueDispatch(t, invocation.ProviderInvocationID)
			ctx := context.Background()
			if err := h.store.QueueAttemptCancel(ctx, executionstore.QueueAttemptCancelRequest{
				CancelOutboxID: "cancel_awaiting", AttemptID: invocation.AttemptID, RunID: invocation.RunID, NodeRunID: invocation.NodeRunID,
				SessionID: invocation.LogicalSessionID, ReasonCode: "run_terminalized", RequestedAt: terminalHandoffFixtureNow, CreatedAt: terminalHandoffFixtureNow,
			}); err != nil {
				t.Fatal(err)
			}
			mustExec(t, h.db, fmt.Sprintf(`UPDATE attempt_cancel_outbox SET handoff_state=%q`, phase))
			adapter := &timeoutCancelObserverAdapter{}
			h.requests.respondWith(adapter)
			for range 3 {
				if admitted, err := h.loop.scheduleAttemptCancellations(ctx); err != nil || admitted != 0 {
					t.Fatalf("unsettled request must only be observed: admitted=%d err=%v", admitted, err)
				}
			}
			assertCancellationHandoff(t, h, invocation.AttemptID, "pending", phase)
			if got := adapter.cancelCalls(); got != 0 {
				t.Fatalf("waiting handoff redispatched %d stops", got)
			}

		})
	}
}
