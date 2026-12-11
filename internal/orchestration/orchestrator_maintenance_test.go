package orchestration

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/testdb"
	"kingdom/internal/workspace"
)

func TestMaintenanceOutboxScanAdvancesPastBusyBatch(t *testing.T) {
	loop, first := completionTimestampFixture(t)
	loop.now = func() time.Time { return time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC) }
	// The first 64 rows belong to attempts still finishing their local handoff.
	if !loop.markExecutionInflight(first.attemptID, first.run.RunID) {
		t.Fatal("reserve first worker")
	}
	defer loop.clearExecutionInflight(first.attemptID)
	busy := []string{first.attemptID}
	var last asyncExecutionResult
	for i := 2; i <= executionOutboxPassLimit+1; i++ {
		result := first
		result.node.NodeID = fmt.Sprintf("intake_%03d", i)
		result.attempt.NodeID = result.node.NodeID
		result.attempt.NodeRunID = fmt.Sprintf("nr_%03d", i)
		result.attemptID = fmt.Sprintf("run_1:%s:1", result.node.NodeID)
		result.occurredAt = time.Date(2026, 9, 30, 11, 59, i, 0, time.UTC).Format(time.RFC3339Nano)
		mustExec(t, loop.db, fmt.Sprintf(`INSERT INTO workflow_nodes
			(workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at)
			VALUES (%q, 'wfdef_1', %q, 'governance', 'work_intake', '2026-09-30T11:59:00Z')`, "wn_"+result.node.NodeID, result.node.NodeID))
		mustExec(t, loop.db, fmt.Sprintf(`INSERT INTO node_runs
			(node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version, started_at)
			VALUES (%q, 'run_1', %q, 1, 1, 'running', 'governance', 'agent_governance', 1, '2026-09-30T11:59:00Z')`, result.attempt.NodeRunID, result.node.NodeID))
		seedCompletionTimestampOutbox(t, loop.db, result)
		if i <= executionOutboxPassLimit {
			if !loop.markExecutionInflight(result.attemptID, result.run.RunID) {
				t.Fatal("reserve worker")
			}
			defer loop.clearExecutionInflight(result.attemptID)
			busy = append(busy, result.attemptID)
		}
		last = result
	}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	if admitted, err := loop.scheduleExecutionOutbox(ctx); err != nil || admitted != 0 {
		t.Fatalf("busy first pass: admitted=%d err=%v", admitted, err)
	}
	if admitted, err := loop.scheduleExecutionOutbox(ctx); err != nil || admitted != 1 {
		t.Fatalf("eligible row after busy batch: admitted=%d err=%v", admitted, err)
	}
	if err := loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	var status string
	if err := loop.db.QueryRow(`SELECT status FROM attempt_outbox WHERE attempt_id = ?`, last.attemptID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "published" {
		t.Fatalf("row beyond busy batch was not projected: %s", status)
	}
	// After a short page the scan wraps to the rows it passed while busy.
	for _, attemptID := range busy {
		loop.clearExecutionInflight(attemptID)
	}
	if admitted := runMaintenanceScan(t, loop, loop.scheduleExecutionOutbox); admitted == 0 {
		t.Fatal("scan did not wrap to the rows that were busy")
	}
	if err := loop.db.QueryRow(`SELECT status FROM attempt_outbox WHERE attempt_id = ?`, first.attemptID).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "published" {
		t.Fatalf("wrapped scan did not project the first busy row: %s", status)
	}
}

// Attempt-keyed cleanup scans pass a page whose attempts are still in flight,
// reach the record after it, and wrap once that short page ends the cycle.
func TestMaintenanceCleanupScanAdvancesPastBusyPageAndWraps(t *testing.T) {
	for _, tc := range []struct {
		name    string
		add     func(t *testing.T, h terminalHandoffHarness, index int) (attemptID string)
		scan    func(*orchestrationLoop, context.Context) (int, error)
		pending string // counts the cleanup records still owed
	}{
		{
			name: "private workspace cleanup",
			// A finished private attempt with its workspace removal still owed.
			add: func(t *testing.T, h terminalHandoffHarness, index int) string {
				attemptID := fmt.Sprintf("run_terminal_handoff:private:%d", index)
				nodeRunID := fmt.Sprintf("nr_private_%03d", index)
				mustExec(t, h.db, `INSERT INTO node_runs(node_run_id,run_id,node_id,attempt,wave,node_status,required_role,agent_id,row_version) VALUES(?,'run_terminal_handoff','implementation',?,1,'failed','builder','agent_terminal_handoff',1)`, nodeRunID, 100+index)
				mustExec(t, h.db, `INSERT INTO attempt_executions(attempt_id,run_id,node_run_id,state,execution_mode,completion_mode,response_only_workspace_cleanup_pending_at,created_at,updated_at) VALUES(?,'run_terminal_handoff',?,'committed_failure','provider_backed','server_response',?,?,?)`, attemptID, nodeRunID, terminalHandoffFixtureNow, terminalHandoffFixtureNow, terminalHandoffFixtureNow)
				return attemptID
			},
			scan:    (*orchestrationLoop).schedulePrivateWorkspaceCleanups,
			pending: `SELECT COUNT(1) FROM attempt_executions WHERE response_only_workspace_cleanup_pending_at IS NOT NULL`,
		},
		{
			name: "provider content cleanup",
			// A settled invocation with its handoff file removal still owed.
			add: func(t *testing.T, h terminalHandoffHarness, index int) string {
				invocation := h.addInvocation(t, index)
				mustExec(t, h.db, `UPDATE provider_invocations SET invocation_state = 'settled_failed', settled_at = ? WHERE provider_invocation_id = ?`, terminalHandoffFixtureNow, invocation.ProviderInvocationID)
				if err := h.store.MarkProviderTerminalHandoffFileCleanupPending(context.Background(), invocation.ProviderInvocationID, terminalHandoffFixtureNow); err != nil {
					t.Fatal(err)
				}
				return invocation.AttemptID
			},
			scan:    (*orchestrationLoop).scheduleProviderContentCleanups,
			pending: `SELECT COUNT(1) FROM provider_invocations WHERE terminal_handoff_file_cleanup_pending_at IS NOT NULL`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			const page = 2
			h := newTerminalHandoffHarness(t)
			h.loop.handoffPassLimit = page
			var busy []string
			for index := 1; index <= page+1; index++ {
				attemptID := tc.add(t, h, index)
				if index <= page {
					if !h.loop.markExecutionInflight(attemptID, "run_terminal_handoff") {
						t.Fatal("reserve in-flight attempt")
					}
					busy = append(busy, attemptID)
				}
			}
			scan := func(ctx context.Context) (int, error) { return tc.scan(h.loop, ctx) }
			if admitted := runMaintenanceScan(t, h.loop, scan); admitted != 0 {
				t.Fatalf("busy first page: admitted=%d, want 0", admitted)
			}
			if admitted := runMaintenanceScan(t, h.loop, scan); admitted != 1 {
				t.Fatalf("record after busy page: admitted=%d, want 1", admitted)
			}
			if pending := countTestRows(t, h.db, tc.pending); pending != page {
				t.Fatalf("cleanup after busy page did not finish: pending=%d, want %d", pending, page)
			}
			for _, attemptID := range busy {
				h.loop.clearExecutionInflight(attemptID)
			}
			if admitted := runMaintenanceScan(t, h.loop, scan); admitted != page {
				t.Fatalf("scan did not wrap to the released page: admitted=%d, want %d", admitted, page)
			}
			if pending := countTestRows(t, h.db, tc.pending); pending != 0 {
				t.Fatalf("wrapped cleanups did not finish: pending=%d", pending)
			}
		})
	}
}

// The handoff-file scan passes a page whose replays fail and stay pending,
// and reaches the handoff after it.
func TestMaintenanceHandoffFileScanAdvancesPastFailedPage(t *testing.T) {
	const page = 2
	h := newTerminalHandoffHarness(t)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 4, 0, time.UTC) }
	var fenced []executionstore.ProviderInvocation
	var last executionstore.ProviderInvocation
	for index := 1; index <= page+1; index++ {
		last = h.addInvocation(t, index)
		h.persistHandoffFileOnly(t, last, index, "2026-03-01T12:00:04Z")
		if index <= page {
			// A changed lease owner fences the replay, so the file stays pending.
			mustExec(t, h.db, `UPDATE attempt_executions SET lease_owner = 'replacement-worker' WHERE attempt_id = ?`, last.AttemptID)
			fenced = append(fenced, last)
		}
	}
	scan := func(ctx context.Context) (int, error) {
		visited, _, err := h.loop.scheduleProviderTerminalHandoffFiles(ctx, page)
		return visited, err
	}
	if visited := runMaintenanceScan(t, h.loop, scan); visited != page {
		t.Fatalf("failed first page: visited=%d, want %d", visited, page)
	}
	for _, invocation := range fenced {
		if _, err := os.Stat(providerTerminalHandoffTestPath(h.runtimeDir, invocation.ProviderInvocationID)); err != nil {
			t.Fatalf("fenced handoff file was not kept: %v", err)
		}
		if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
			t.Fatalf("fenced replay persisted %d rows", count)
		}
	}
	runMaintenanceScan(t, h.loop, scan)
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, last.ProviderInvocationID); count != 1 {
		t.Fatalf("handoff after failed page was not replayed: rows=%d", count)
	}
}

// The worktree cleanup scan passes a batch whose run workspaces are busy,
// reaches the run after it, and wraps once that short batch ends the cycle.
func TestMaintenanceWorktreeCleanupScanAdvancesPastBusyBatchAndWraps(t *testing.T) {
	db := testdb.Open(t)
	seedMinimumGraph(t, db)
	now := time.Date(2026, 9, 30, 12, 0, 0, 0, time.UTC)
	root := t.TempDir()
	loop := &orchestrationLoop{db: db, runWorktrees: workspace.NewRunWorktreeStore(db), now: func() time.Time { return now }}
	var unlocks []func()
	for index := 1; index <= runWorktreeCleanupBatchSize+1; index++ {
		runID := fmt.Sprintf("run_cleanup_%03d", index)
		mustExec(t, db, `INSERT INTO workflow_runs
			(run_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at)
			SELECT ?, work_order_id, workflow_definition_id, 'failed', plan_state, 1, created_at, updated_at FROM workflow_runs WHERE run_id = 'run_1'`, runID)
		mustExec(t, db, `INSERT INTO run_worktrees
			(run_id, repo_common_dir, main_worktree_root, project_relpath, worktree_name, seed_commit_oid, state, created_at, last_used_at, cleanup_after)
			VALUES (?, ?, ?, '.', ?, 'seed', 'cleanup_pending', ?, ?, ?)`,
			runID, filepath.Join(root, ".git"), root, runID, now.Format(time.RFC3339), now.Format(time.RFC3339), now.Format(time.RFC3339))
		if index <= runWorktreeCleanupBatchSize {
			unlocks = append(unlocks, loop.lockRunWorkspace(runID))
		}
	}
	if admitted := runMaintenanceScan(t, loop, loop.scheduleWorktreeCleanups); admitted != 0 {
		t.Fatalf("busy first batch: admitted=%d, want 0", admitted)
	}
	if admitted := runMaintenanceScan(t, loop, loop.scheduleWorktreeCleanups); admitted != 1 {
		t.Fatalf("run after busy batch: admitted=%d, want 1", admitted)
	}
	for _, unlock := range unlocks {
		unlock()
	}
	if admitted := runMaintenanceScan(t, loop, loop.scheduleWorktreeCleanups); admitted == 0 {
		t.Fatal("scan did not wrap to the released batch")
	}
	// The fixture has no real repository, so the worker records a failed
	// cleanup; leaving cleanup_pending proves it ran.
	record, err := loop.runWorktrees.GetByRun(context.Background(), "run_cleanup_001")
	if err != nil || record.State == workspace.RunWorktreeStateCleanupPending {
		t.Fatalf("wrapped scan did not run cleanup for the first released run: state=%q err=%v", record.State, err)
	}
}

func TestProviderWorkerEndsAtDurableHandoffBeforeSnapshotFinalization(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	target, err := h.fsStore.GetExecutionTarget(context.Background(), invocation.RunID)
	if err != nil {
		t.Fatal(err)
	}
	job.workspacePath = target.ExecutionRoot
	job.baseSnapshotID = h.baselineSnapshotID
	job.sessionID = invocation.LogicalSessionID
	job.expectedLeaseExpiresAt = "2099-03-01T12:10:00Z"
	h.requests.respondWith(newScriptedExecutionAdapter(nil))
	h.loop.asyncDrain = newExecutionDrainTracker()
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 2, 0, time.UTC) }
	unlock := h.loop.lockRunWorkspace(invocation.RunID)
	locked := true
	defer func() {
		if locked {
			unlock()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	if !h.loop.startAsyncExecution(ctx, job) {
		t.Fatal("provider worker was not admitted")
	}
	if err := h.loop.waitForAsyncDrain(ctx); err != nil {
		t.Fatalf("provider worker waited for filesystem finalization: %v", err)
	}
	var snapshot string
	if err := h.db.QueryRow(`SELECT COALESCE(result_snapshot_id, '') FROM attempt_executions WHERE attempt_id=?`, invocation.AttemptID).Scan(&snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot != "" {
		t.Fatalf("provider worker captured a result snapshot: %s", snapshot)
	}
	handoffs, err := h.store.ListPendingProviderTerminalHandoffs(ctx, "", 1)
	if err != nil || len(handoffs) != 1 {
		t.Fatalf("worker did not leave durable finalization: handoffs=%d err=%v", len(handoffs), err)
	}
	if got := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_completion_settlements`); got != 0 {
		t.Fatal("provider worker settled synchronously")
	}
	if admitted, err := h.loop.scheduleProviderTerminalFinalization(ctx); err != nil || admitted != 0 {
		t.Fatalf("busy canonical workspace: admitted=%d err=%v", admitted, err)
	}
	unlock()
	locked = false
	if admitted, err := h.loop.scheduleProviderTerminalFinalization(ctx); err != nil || admitted != 1 {
		t.Fatalf("admit shared finalizer: admitted=%d err=%v", admitted, err)
	}
	if err := h.loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeSuccess {
		t.Fatalf("shared finalizer settlement: found=%t outcome=%s err=%v", found, settlement.Outcome, err)
	}
	if err := h.db.QueryRow(`SELECT COALESCE(result_snapshot_id, '') FROM attempt_executions WHERE attempt_id=?`, invocation.AttemptID).Scan(&snapshot); err != nil || snapshot == "" {
		t.Fatalf("finalizer did not capture canonical result: snapshot=%q err=%v", snapshot, err)
	}
}

func TestCancellationStopRunsInItsOwnSlotAndNeverRestoresTheWorkspace(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	if err := h.store.QueueAttemptCancel(context.Background(), executionstore.QueueAttemptCancelRequest{
		CancelOutboxID: "cancel_stop_slot", AttemptID: invocation.AttemptID, RunID: invocation.RunID, NodeRunID: invocation.NodeRunID,
		SessionID: invocation.LogicalSessionID, ReasonCode: "run_terminalized", RequestedAt: terminalHandoffFixtureNow, CreatedAt: terminalHandoffFixtureNow,
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	target, err := h.fsStore.GetExecutionTarget(ctx, invocation.RunID)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.fsStore.UpdateExecutionTargetState(ctx, invocation.RunID, "attempt_dirty", target.TrustedSnapshotID, invocation.AttemptID, "2026-03-01T12:01:00Z"); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target.ExecutionRoot, "README.md")
	if err := os.WriteFile(path, []byte("unfinished provider changes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
		_ = h.loop.waitForMaintenance(ctx)
	}()
	for i := 0; i < defaultMaintenanceLimit; i++ {
		if !h.loop.tryScheduleMaintenance(ctx, maintenanceRequest{kind: "finalize", attemptID: fmt.Sprintf("other-%d", i)}, func(ctx context.Context) error {
			select {
			case <-release:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}) {
			t.Fatal("could not saturate filesystem capacity")
		}
	}
	adapter := &timeoutCancelObserverAdapter{}
	h.requests.respondWith(adapter)
	if admitted, err := h.loop.scheduleAttemptCancellations(ctx); err != nil || admitted != 1 {
		t.Fatalf("bounded stop blocked by filesystem workers: admitted=%d err=%v", admitted, err)
	}
	for {
		h.loop.execMu.Lock()
		active := false
		for _, kind := range h.loop.maintenance.active {
			if kind == "cancel_stop" {
				active = true
			}
		}
		changed := h.loop.maintenance.changed
		h.loop.execMu.Unlock()
		if !active {
			break
		}
		select {
		case <-changed:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if got := adapter.cancelCalls(); got != 1 {
		t.Fatalf("provider stops=%d, want the one the stop slot sent", got)
	}
	// The request's resources are not closed until its worker settles it, so the
	// handoff waits for that proof instead of restoring the workspace.
	assertCancellationHandoff(t, h, invocation.AttemptID, "pending", "awaiting_quiescence")
	if content, err := os.ReadFile(path); err != nil || string(content) != "unfinished provider changes\n" {
		t.Fatalf("stop slot performed filesystem restoration: content=%q err=%v", content, err)
	}
}

func TestMaintenanceDrainReportsMalformedDurableHandoff(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	h.persistHandoffJob(t, invocation, 1)
	mustExec(t, h.db, `UPDATE provider_terminal_handoffs SET payload_json='{}'`)
	runtime := &Runtime{orchestrator: h.loop, completionEvery: time.Millisecond}
	defer runtime.stopMaintenance()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	err := runtime.drainMaintenance(ctx)
	if err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("malformed handoff was retried until deadline instead of reporting failure: %v", err)
	}
	if err := h.loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
}
