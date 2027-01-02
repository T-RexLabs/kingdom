package orchestration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/core/schemas"
	"kingdom/internal/execution/providerrequest"
	executionstore "kingdom/internal/execution/store"
	"kingdom/internal/processguardian"
	"kingdom/internal/providers/opencode"
	"kingdom/internal/runtimefs"
	"kingdom/internal/state"
	"kingdom/internal/testutil"
	"kingdom/internal/testutil/attemptcancel"
	"kingdom/internal/testutil/testdb"
)

func TestLargeContentFileOnlyHandoffReplaysAfterCrashAndLeaseExpiry(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	// Too large to keep inline, and larger than the 64 KiB this test allows the handoff file.
	text := strings.Repeat("terminal response\n", 256*1024/len("terminal response\n"))
	if len(text) <= max(providerContentInlineBytes, 64*1024) {
		t.Fatal("fixture must be stored as content, not inline")
	}
	h.configureSuccessfulHandoff(t, &job, text)
	if err := h.loop.markProviderTerminalHandoffPending(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	mustExec(t, h.db, `CREATE TRIGGER interrupt_content_handoff BEFORE INSERT ON provider_terminal_handoffs BEGIN SELECT RAISE(ABORT,'simulated crash before DB handoff'); END`)
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err == nil {
		t.Fatal("expected interrupted DB handoff")
	}
	file, found, err := h.fsStore.ReadProviderTerminalHandoff(invocation.ProviderInvocationID)
	if err != nil || !found || len(file.Wire) > 64*1024 {
		t.Fatalf("compact durable file: found=%t bytes=%d err=%v", found, len(file.Wire), err)
	}
	wire, err := decodeProviderTerminalHandoffWire(file.Wire)
	if err != nil {
		t.Fatal(err)
	}
	ref := wire.StreamObservation.CanonicalTerminalTextRef
	if ref == nil || wire.StreamObservation.CanonicalTerminalText != "" {
		t.Fatal("terminal content remained inline")
	}
	if err := h.fsStore.CopyProviderContent(*ref, io.Discard); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_contents`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial DB content survived crash: count=%d err=%v", count, err)
	}
	mustExec(t, h.db, `DROP TRIGGER interrupt_content_handoff`)
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at='2026-03-01T12:01:00Z'`)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 2, 0, 0, time.UTC) }
	if err := h.loop.recoverProviderTerminalHandoffFile(context.Background(), invocation); err != nil {
		t.Fatalf("file-only replay: %v", err)
	}
	handoff, found, err := h.store.GetProviderTerminalHandoff(context.Background(), executionstore.ProviderTerminalHandoffID(invocation.ProviderInvocationID))
	if err != nil || !found || len(handoff.PayloadJSON) > 64*1024 || len(handoff.StreamObservationJSON) > 64*1024 {
		t.Fatalf("DB handoff not compact: found=%t err=%v", found, err)
	}
	// The request's events and messages are empty lists, stored once.
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_contents WHERE size_bytes > ?`, len("[]")).Scan(&count); err != nil || count != 1 {
		t.Fatalf("terminal/output content duplicated: count=%d err=%v", count, err)
	}
	if err := h.fsStore.CopyProviderContent(*ref, io.Discard); err == nil {
		t.Fatal("staging content retained after canonical ingestion")
	}
	if err := h.loop.convergeProviderTerminalHandoff(context.Background(), handoff); err != nil {
		t.Fatalf("settlement replay: %v", err)
	}
	var outcome string
	var size int
	if err := h.db.QueryRow(`SELECT outcome,length(final_text) FROM provider_completion_settlements WHERE provider_invocation_id=?`, invocation.ProviderInvocationID).Scan(&outcome, &size); err != nil || outcome != "success" || size != 0 {
		t.Fatalf("settlement outcome=%s size=%d err=%v", outcome, size, err)
	}
	var payload string
	if err := h.db.QueryRow(`SELECT payload_json FROM attempt_outbox WHERE attempt_id=?`, invocation.AttemptID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if len(payload) > 64*1024 {
		t.Fatalf("outbox repeated large content: %d bytes", len(payload))
	}
	result, err := decodeExecutionPayloadJSON(payload, "large outbox")
	if err != nil {
		t.Fatal(err)
	}
	if err := h.loop.hydrateProviderPayloadContent(context.Background(), payload, &result); err != nil {
		t.Fatal(err)
	}
	if len(result.outputText) > 32*1024 || result.providerStreamObservation.CanonicalTerminalTextRef == nil {
		t.Fatal("outbox replay materialized canonical output")
	}
	if err := h.store.CopyProviderContent(context.Background(), *result.providerStreamObservation.CanonicalTerminalTextRef, io.Discard); err != nil {
		t.Fatal(err)
	}
	if err := h.db.QueryRow(`SELECT sum(length(content)) FROM provider_content_chunks`).Scan(&count); err != nil || count != len(strings.TrimSpace(text))+len("[]") {
		t.Fatalf("settlement did not retain exactly one content copy: bytes=%d err=%v", count, err)
	}
}

const terminalHandoffFixtureNow = "2026-03-01T12:00:00Z"

func TestRuntimeGracefulCloseWaitsForHandoffReadersToDrain(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	tracker := newExecutionDrainTracker()
	tracker.Start()
	h.loop.asyncDrain = tracker
	done := make(chan error)
	close(done)
	runtime := &Runtime{orchestrator: h.loop, started: true, periodicDone: done, dispatchDone: done, completionDone: done}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runtime.GracefulClose(ctx); err == nil {
		t.Fatal("expected incomplete drain")
	}
	tracker.Done()
	if err := runtime.GracefulClose(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestReferencedResponseProjectionIsCompleteAndIdempotentWithOneConnection(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	h.db.SetMaxOpenConns(1)
	mustExec(t, h.db, `INSERT INTO roles(role_id,display_name,can_spawn,created_at) VALUES('coordinator','Coordinator',1,'2026-03-01T12:00:00Z')`)
	mustExec(t, h.db, `UPDATE agents SET role_id='coordinator'`)
	mustExec(t, h.db, `UPDATE workflow_nodes SET required_role='coordinator',node_class='advisory_synthesis'`)
	invocation := h.addInvocation(t, 1)
	mustExec(t, h.db, `UPDATE node_runs SET required_role='coordinator'`)
	job := h.runningHandoffJob(t, invocation, 1)
	job.node.RequiredRole = "coordinator"
	job.node.NodeClass = "advisory_synthesis"
	job.attempt.RequiredRole = "coordinator"
	body := strings.Repeat("full canonical response\n", 450000)
	h.configureSuccessfulHandoff(t, &job, body)
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	if err := h.loop.commitProviderExecutionCompletion(ctx, job); err != nil {
		t.Fatal(err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID)
	if err != nil || !found || settlement.FinalTextRef == nil || settlement.FinalText != "" {
		t.Fatalf("stream settlement=%+v err=%v", settlement, err)
	}
	job.providerStreamObservation.CanonicalTerminalText = ""
	job.providerStreamObservation.CanonicalTerminalTextRef = settlement.FinalTextRef
	job.outputText = settlement.FinalTextPreview
	h.loop.bindCanonicalTerminalReader(&job)
	for replay := range 2 {
		// Publication attempts currently use clock-derived batch identities;
		// this regression exercises content/reader replay across attempts.
		h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, replay, 0, time.UTC) }
		if err := h.loop.persistReferencedResponseSnapshot(ctx, job, terminalHandoffFixtureNow); err != nil {
			t.Fatal(err)
		}
	}
	var size int64
	if err := h.db.QueryRow(`SELECT sum(length(content)) FROM artifact_content_chunks`).Scan(&size); err != nil {
		t.Fatal(err)
	}
	want := int64(len("# Node Response Snapshot\n\n") + len(strings.TrimSpace(body)) + 1)
	if size != want {
		t.Fatalf("response artifact size=%d want=%d; preview must not become canonical artifact", size, want)
	}
	var count int
	if err := h.db.QueryRow(`SELECT count(*) FROM artifacts`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("replayed artifact count=%d err=%v", count, err)
	}
}

func TestReferencedHandoffAndSettlementReplayAfterSourceFilesAreRetired(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	body := strings.Repeat("canonical response\n", 250000)
	body = strings.TrimSpace(body)
	h.configureSuccessfulHandoff(t, &job, body)
	path := filepath.Join(t.TempDir(), "terminal")
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	ref := providerexecution.ReferenceText(invocation.ProviderInvocationID, body)
	job.providerStreamObservation.CanonicalTerminalText = ""
	job.providerStreamObservation.CanonicalTerminalTextRef = &ref
	job.providerStreamObservation.StagedTerminalContent = &providerexecution.StagedContent{Reference: ref, Path: path}
	job.outputText = body[:4096]
	original := job
	if err := h.loop.markProviderTerminalHandoffPending(context.Background(), job); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("source was not retired: %v", err)
	}
	mustExec(t, h.db, `UPDATE attempt_executions SET lease_expires_at='2026-03-01T12:01:00Z'`)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 2, 0, 0, time.UTC) }
	replay := original
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &replay); err != nil {
		t.Fatalf("durable handoff replay required retired files: %v", err)
	}
	if err := h.loop.commitProviderExecutionCompletion(context.Background(), replay); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.commitProviderExecutionCompletion(context.Background(), original); err != nil {
		t.Fatalf("canonical settlement replay required retired files: %v", err)
	}
	var count int
	if err := h.db.QueryRow(`SELECT count(*) FROM provider_completion_settlements`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("settlements=%d err=%v", count, err)
	}
}

type terminalHandoffHarness struct {
	db                 *sql.DB
	store              *executionstore.Store
	fsStore            *runtimefs.Store
	requests           *requestFixture
	loop               *orchestrationLoop
	runtimeDir         string
	projectRoot        string
	baselineSnapshotID string
}

func newTerminalHandoffHarness(t *testing.T) terminalHandoffHarness {
	t.Helper()
	db := testdb.Open(t)
	mustExec(t, db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('builder', 'Builder', 0, '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO agents (agent_id, role_id, status, parent_agent_id, spawn_depth, created_at, updated_at) VALUES ('agent_terminal_handoff', 'builder', 'busy', NULL, 0, '2026-03-01T12:00:00Z', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO work_orders (work_order_id, work_order_title, work_order_text, metadata_json, created_at) VALUES ('work_order_terminal_handoff', 'Terminal handoff', 'text', '{}', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_definitions (workflow_definition_id, workflow_name, workflow_version, definition_json, created_at) VALUES ('wfdef_terminal_handoff', 'terminal-handoff', 'v1', '{}', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_nodes (workflow_node_id, workflow_definition_id, node_id, required_role, node_class, created_at) VALUES ('wn_terminal_handoff', 'wfdef_terminal_handoff', 'implementation', 'builder', 'delegated_execution', '2026-03-01T12:00:00Z')`)
	mustExec(t, db, `INSERT INTO workflow_runs (run_id, campaign_id, work_order_id, workflow_definition_id, run_status, plan_state, row_version, created_at, updated_at) VALUES ('run_terminal_handoff', NULL, 'work_order_terminal_handoff', 'wfdef_terminal_handoff', 'running', 'approved', 1, '2026-03-01T12:00:00Z', '2026-03-01T12:00:00Z')`)

	runtimeDir := t.TempDir()
	fsStore, err := runtimefs.NewStore(db, runtimeDir)
	if err != nil {
		t.Fatalf("new runtime fs store: %v", err)
	}
	projectRoot := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectRoot, "README.md"), []byte("trusted baseline\n"), 0o644); err != nil {
		t.Fatalf("write trusted project baseline: %v", err)
	}
	baselineSnapshotID := "snap_terminal_handoff_baseline"
	baseline, err := fsStore.CaptureSnapshot(context.Background(), runtimefs.CaptureSnapshotRequest{
		SnapshotID: baselineSnapshotID, RunID: "run_terminal_handoff", SnapshotKind: "baseline", RootPath: projectRoot, CreatedAt: terminalHandoffFixtureNow,
	})
	if err != nil {
		t.Fatalf("capture terminal handoff baseline: %v", err)
	}
	target, err := fsStore.EnsureExecutionTarget(context.Background(), runtimefs.EnsureExecutionTargetRequest{
		RunID: "run_terminal_handoff", TargetMode: PublishModeDirect, SourceRoot: projectRoot, ExecutionRoot: fsStore.RunTargetRoot("run_terminal_handoff"), PublishRoot: projectRoot,
		SourceSnapshotID: baseline.SnapshotID, TrustedSnapshotID: baseline.SnapshotID, PublishedSnapshotID: baseline.SnapshotID,
		State: "trusted", CreatedAt: terminalHandoffFixtureNow, UpdatedAt: terminalHandoffFixtureNow,
	})
	if err != nil {
		t.Fatalf("create terminal handoff execution target: %v", err)
	}
	if err := fsStore.RestoreSnapshot(context.Background(), baseline.SnapshotID, target.ExecutionRoot, runtimefs.FileRecord{}); err != nil {
		t.Fatalf("restore terminal handoff execution target: %v", err)
	}
	schemaSet, err := schemas.Load()
	if err != nil {
		t.Fatalf("load schemas: %v", err)
	}
	store := executionstore.New(db)
	requests := newRequestFixture(db, nil)
	loop := &orchestrationLoop{
		db:             db,
		provider:       requests.provider,
		transition:     state.NewTransitionService(db, schemaSet),
		validator:      state.NewWorkerOutputValidator(db, schemaSet),
		executionStore: store,
		events:         state.NewAttemptEventIngestor(db, schemaSet),
		fsStore:        fsStore,
		schemas:        schemaSet,
		yoloRoot:       projectRoot,
		publishMode:    PublishModeDirect,
		now: func() time.Time {
			return time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC)
		},
		sleep: func(time.Duration) {},
	}
	return terminalHandoffHarness{db: db, store: store, fsStore: fsStore, requests: requests, loop: loop, runtimeDir: runtimeDir, projectRoot: projectRoot, baselineSnapshotID: baselineSnapshotID}
}

func (h terminalHandoffHarness) addInvocation(t *testing.T, index int) executionstore.ProviderInvocation {
	t.Helper()
	nodeRunID := fmt.Sprintf("nr_terminal_handoff_%03d", index)
	attemptID := fmt.Sprintf("run_terminal_handoff:implementation:%d", index)
	invocationID := fmt.Sprintf("pinv_terminal_handoff_%03d", index)
	sessionID := fmt.Sprintf("session_terminal_handoff_%03d", index)
	owner := fmt.Sprintf("handoff-worker-%03d", index)
	mustExec(t, h.db, fmt.Sprintf(`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version, started_at, finished_at) VALUES (%q, 'run_terminal_handoff', 'implementation', %d, 1, 'running', 'builder', 'agent_terminal_handoff', 1, %q, NULL)`, nodeRunID, index, terminalHandoffFixtureNow))
	if err := h.store.EnqueueAttempt(context.Background(), executionstore.EnqueueAttemptRequest{
		AttemptID:      attemptID,
		RunID:          "run_terminal_handoff",
		NodeRunID:      nodeRunID,
		ExecutionMode:  executionstore.ExecutionModeProviderBacked,
		CompletionMode: executionstore.ProviderCompletionModeServerResponse,
		SessionRef:     sessionID,
		CreatedAt:      terminalHandoffFixtureNow,
	}); err != nil {
		t.Fatalf("enqueue provider attempt %d: %v", index, err)
	}
	if _, err := h.db.Exec(`UPDATE attempt_executions SET base_snapshot_id = ? WHERE attempt_id = ?`, h.baselineSnapshotID, attemptID); err != nil {
		t.Fatalf("record provider attempt %d base snapshot: %v", index, err)
	}
	claim, acquired, err := h.store.ClaimQueuedProviderAttempt(context.Background(), executionstore.ClaimQueuedProviderAttemptRequest{
		AttemptID:  attemptID,
		LeaseOwner: owner,
		LeaseUntil: "2099-03-01T12:10:00Z",
		ClaimedAt:  terminalHandoffFixtureNow,
	})
	if err != nil || !acquired {
		t.Fatalf("claim provider attempt %d: claim=%#v acquired=%t err=%v", index, claim, acquired, err)
	}
	prepared := h.requests.prepare(t, attemptID, invocationID)
	invocation, err := h.store.ActivateProviderInvocation(context.Background(), executionstore.ActivateProviderInvocationRequest{
		RequestIdentity:      prepared.Identity,
		ProviderInvocationID: invocationID,
		AttemptID:            attemptID,
		RunID:                "run_terminal_handoff",
		NodeRunID:            nodeRunID,
		LogicalSessionID:     sessionID,
		ProviderSessionID:    prepared.ProviderSessionID,
		CompletionMode:       executionstore.ProviderCompletionModeServerResponse,
		IssuedAt:             terminalHandoffFixtureNow,
		CreatedAt:            terminalHandoffFixtureNow,
		OpenedAt:             terminalHandoffFixtureNow,
		ExpectedLeaseOwner:   claim.LeaseOwner,
		ExpectedLeaseVersion: claim.LeaseVersion,
	})
	if err != nil {
		t.Fatalf("activate provider invocation %d: %v", index, err)
	}
	mustExec(t, h.db, fmt.Sprintf(`UPDATE attempt_executions SET state = 'running', started_at = %q, updated_at = %q WHERE attempt_id = %q`, terminalHandoffFixtureNow, terminalHandoffFixtureNow, attemptID))
	return invocation
}

func (h terminalHandoffHarness) runningHandoffJob(t *testing.T, invocation executionstore.ProviderInvocation, index int) asyncExecutionResult {
	t.Helper()
	job := h.baseHandoffJob(invocation, index)
	mustExec(t, h.db, fmt.Sprintf(`UPDATE attempt_executions SET state = 'running', started_at = %q WHERE attempt_id = %q`, terminalHandoffFixtureNow, invocation.AttemptID))
	return job
}

// configureSuccessfulHandoff runs the job's prepared request to a successful
// answer, so the job carries the verified terminal that settlement requires.
func (h terminalHandoffHarness) configureSuccessfulHandoff(t *testing.T, job *asyncExecutionResult, output string) {
	t.Helper()
	h.requests.complete(t, job, output)
}

func persistProviderTerminalHandoffForTest(t *testing.T, loop *orchestrationLoop, job *asyncExecutionResult) {
	t.Helper()
	if loop == nil || job == nil {
		t.Fatal("orchestration loop and execution result are required")
	}
	if loop.executionStore == nil && loop.db != nil {
		loop.executionStore = executionstore.New(loop.db)
	}
	if loop.fsStore == nil {
		fsStore, err := runtimefs.NewStore(loop.db, t.TempDir())
		if err != nil {
			t.Fatalf("new runtime filesystem store: %v", err)
		}
		loop.fsStore = fsStore
	}
	if loop.now == nil {
		loop.now = time.Now
	}
	job.attempt.ExecutionMode = executionstore.ExecutionModeProviderBacked
	job.attempt.CompletionMode = executionstore.ProviderCompletionModeServerResponse
	job.completionMode = executionstore.ProviderCompletionModeServerResponse
	if err := loop.persistProviderTerminalHandoff(context.Background(), job); err != nil {
		t.Fatalf("persist provider terminal handoff: %v", err)
	}
}

func (h terminalHandoffHarness) persistHandoffJob(t *testing.T, invocation executionstore.ProviderInvocation, index int) asyncExecutionResult {
	t.Helper()
	job := h.runningHandoffJob(t, invocation, index)
	h.configureSuccessfulHandoff(t, &job, "Builder complete.")
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err != nil {
		t.Fatalf("persist terminal handoff: %v", err)
	}
	return job
}

// A provider can accept a request and finish it before Kingdom commits the
// launch it observed. The launch travels with the terminal handoff, so
// settling the handoff records the start before the node finishes.
func TestSettlementRecordsTheLaunchItsObservationDidNotCommit(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	mustExec(t, h.db, `UPDATE node_runs SET node_status = 'starting', started_at = NULL WHERE node_run_id = ?`, invocation.NodeRunID)
	mustExec(t, h.db, `UPDATE attempt_executions SET state = 'starting', started_at = NULL WHERE attempt_id = ?`, invocation.AttemptID)
	job := h.baseHandoffJob(invocation, 1)
	job.launchObservedAt = "2026-03-01T12:00:01Z"
	h.configureSuccessfulHandoff(t, &job, "Builder complete.")
	ctx := context.Background()
	if err := h.loop.markProviderTerminalHandoffPending(ctx, job); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.persistProviderTerminalHandoff(ctx, &job); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.convergeProviderTerminalHandoff(ctx, mustProviderTerminalHandoff(t, h.store, job.terminalHandoffID)); err != nil {
		t.Fatal(err)
	}
	if _, err := h.loop.drainExecutionOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	var status, startedAt string
	if err := h.db.QueryRow(`SELECT node_status, COALESCE(started_at, '') FROM node_runs WHERE node_run_id = ?`, invocation.NodeRunID).Scan(&status, &startedAt); err != nil {
		t.Fatal(err)
	}
	if status != "succeeded" || startedAt != job.launchObservedAt {
		t.Fatalf("node is %s, started at %q; want succeeded, started at %q", status, startedAt, job.launchObservedAt)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM attempt_event_log WHERE attempt_id = ? AND event_type = 'attempt.started'`, invocation.AttemptID); count != 1 {
		t.Fatalf("attempt.started events = %d, want 1", count)
	}
}

func TestTimeoutOwnedSettlementMarksHandoffPendingBeforeFallbackPublication(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	timeoutErr := errors.New("Provider execution exceeded its inactivity budget.")
	response := h.requests.run(t, job.attemptID, job.providerInvocationID, opencode.ExecuteResponse{
		Outcome:           opencode.ExecutionOutcome{State: "failed", ReasonCode: "timeout", FailureText: timeoutErr.Error(), EvidenceSource: "stream"},
		StreamObservation: opencode.InvocationStreamObservation{TimedOut: true},
	}, timeoutErr)
	applyExecuteResponseToAsyncResult(&job, response, timeoutErr)

	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 3, 0, time.UTC) }
	if err := h.loop.commitProviderExecutionCompletion(context.Background(), job); err != nil {
		t.Fatalf("commit timeout-owned provider completion: %v", err)
	}

	var pendingAt, recoveryAt sql.NullString
	if err := h.db.QueryRow(`SELECT terminal_handoff_pending_at, terminal_recovery_required_at FROM provider_invocations WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID).Scan(&pendingAt, &recoveryAt); err != nil {
		t.Fatalf("load timeout handoff markers: %v", err)
	}
	if !pendingAt.Valid || recoveryAt.Valid {
		t.Fatalf("timeout fallback handoff markers pending=%#v recovery=%#v", pendingAt, recoveryAt)
	}
	var settlementCount int
	if err := h.db.QueryRow(`SELECT COUNT(1) FROM provider_completion_settlements WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID).Scan(&settlementCount); err != nil || settlementCount != 1 {
		t.Fatalf("timeout-owned settlement rows=%d err=%v, want 1", settlementCount, err)
	}
	if _, found, err := h.fsStore.ReadProviderTerminalHandoff(invocation.ProviderInvocationID); err != nil || found {
		t.Fatalf("timeout-owned fallback left its consumed handoff file: found=%t err=%v", found, err)
	}
}

func TestRejectedProviderTerminalHandoffPendingDoesNotFenceActiveInvocation(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	job.expectedLeaseOwner = "stale-worker"

	err := h.loop.markProviderTerminalHandoffPending(context.Background(), job)
	if err == nil {
		t.Fatal("mark provider terminal handoff pending unexpectedly accepted stale lease owner")
	}
	if err := h.loop.markProviderTerminalRecoveryRequired(context.Background(), job); err == nil {
		t.Fatal("mark provider terminal recovery required unexpectedly accepted stale lease owner")
	}

	var pendingAt, recoveryAt sql.NullString
	if err := h.db.QueryRow(`SELECT terminal_handoff_pending_at, terminal_recovery_required_at FROM provider_invocations WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID).Scan(&pendingAt, &recoveryAt); err != nil {
		t.Fatalf("load rejected handoff markers: %v", err)
	}
	if pendingAt.Valid || recoveryAt.Valid {
		t.Fatalf("rejected handoff write fenced active invocation: pending=%#v recovery=%#v", pendingAt, recoveryAt)
	}
}

func TestTerminalHandoffReplaySerializesAgainstLostHandoffSettlement(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	h.configureSuccessfulHandoff(t, &job, "Builder complete.")
	if err := h.loop.markProviderTerminalHandoffPending(context.Background(), job); err != nil {
		t.Fatalf("mark handoff pending: %v", err)
	}
	persistHandoffFileOnlyFromJob(t, h, job, "2026-03-01T12:00:03Z")
	candidate, found, err := h.store.GetProviderInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found {
		t.Fatalf("load file replay candidate: found=%t err=%v", found, err)
	}

	lostJob := job
	lostJob.outcome = opencode.ExecutionOutcome{State: "failed", ReasonCode: "provider_terminal_handoff_lost", FailureText: "lost terminal handoff", EvidenceSource: "request"}
	lostJob.err = errors.New(lostJob.outcome.FailureText)
	unlock := h.loop.lockProviderTerminalHandoffFile(invocation.ProviderInvocationID)
	recoveryStarted := make(chan struct{})
	recoveryDone := make(chan error, 1)
	go func() {
		close(recoveryStarted)
		recoveryDone <- h.loop.recoverProviderTerminalHandoffFile(context.Background(), candidate)
	}()
	<-recoveryStarted
	lostStarted := make(chan struct{})
	lostDone := make(chan error, 1)
	go func() {
		close(lostStarted)
		lostDone <- h.loop.commitLostHandoffFailure(context.Background(), lostJob)
	}()
	<-lostStarted
	select {
	case err := <-recoveryDone:
		unlock()
		t.Fatalf("file replay bypassed the invocation lock: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	select {
	case err := <-lostDone:
		unlock()
		t.Fatalf("lost-handoff settlement bypassed the invocation lock: %v", err)
	case <-time.After(25 * time.Millisecond):
	}
	unlock()
	if err := <-recoveryDone; err != nil {
		t.Fatalf("recover file-backed handoff: %v", err)
	}
	if err := <-lostDone; err != nil {
		t.Fatalf("settle lost handoff after replay: %v", err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_completion_settlements WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("lost-handoff path settled before canonical handoff convergence: rows=%d", count)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 1 {
		t.Fatalf("replayed durable handoff rows=%d, want 1", count)
	}

	finalizePendingHandoffsThroughMaintenance(t, h.loop)
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeSuccess {
		t.Fatalf("concurrent replay settlement found=%t settlement=%#v err=%v", found, settlement, err)
	}
	if _, found, err := h.fsStore.ReadProviderTerminalHandoff(invocation.ProviderInvocationID); err != nil || found {
		t.Fatalf("concurrent replay left an orphan handoff file: found=%t err=%v", found, err)
	}
	cleanupCandidates, err := h.store.ListProviderTerminalHandoffFileCleanupCandidates(context.Background(), "", 1)
	if err != nil || len(cleanupCandidates) != 0 {
		t.Fatalf("concurrent replay left cleanup debt: candidates=%#v err=%v", cleanupCandidates, err)
	}
}

func TestAttemptCancellationClosesAdmissionToFurtherCommandGuardians(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	ctx := context.Background()
	invocation, found, err := h.store.GetProviderInvocation(ctx, "pinv_terminal_handoff_001")
	if err != nil || !found {
		t.Fatalf("load invocation: found=%t err=%v", found, err)
	}
	guards, err := h.store.ListPendingProviderCommandGuardians(ctx, "", 1)
	if err != nil || len(guards) != 1 {
		t.Fatalf("load original command guard: guards=%v err=%v", guards, err)
	}
	guard := guards[0]
	// A second command was admitted before cancellation but has not launched.
	h.requests.claimCommand(t, invocation.ProviderInvocationID)
	// Cancellation is queued in the same transaction that closes admission, so
	// the admitted command cannot gain a guardian afterwards.
	tx, err := h.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := providerrequest.CloseAttemptAdmissionTx(ctx, tx, invocation.AttemptID, "2026-03-01T12:00:05Z"); err != nil {
		_ = tx.Rollback()
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	_, err = h.store.AcknowledgeProviderCommandGuardian(ctx, executionstore.AcknowledgeProviderCommandGuardianRequest{
		GuardID: "guard_after_cancellation", ProviderInvocationID: invocation.ProviderInvocationID,
		AttemptID: invocation.AttemptID, RunID: invocation.RunID, NodeRunID: invocation.NodeRunID,
		CommandOrdinal: 2, Platform: guard.Platform, GuardianPID: 1002, GuardianIdentityToken: "guardian-after-cancel",
		ChildPID: 2002, ChildIdentityToken: "child-after-cancel", TreeID: "2002", TreeIdentityToken: "tree-after-cancel",
		QuiescenceCapability: "capability-after-cancel", ExpectedLeaseOwner: guard.LeaseOwner, ExpectedLeaseVersion: guard.LeaseVersion,
		StartedAt: "2026-03-01T12:10:00Z", AcknowledgedAt: "2026-03-01T12:10:00Z",
	})
	if err == nil || !strings.Contains(err.Error(), "admission is closed") {
		t.Fatalf("cancelled attempt acknowledged a subsequent command: %v", err)
	}
}

func (h terminalHandoffHarness) persistHandoffFileOnly(t *testing.T, invocation executionstore.ProviderInvocation, index int, createdAt string) asyncExecutionResult {
	t.Helper()
	job := h.runningHandoffJob(t, invocation, index)
	h.configureSuccessfulHandoff(t, &job, "Builder complete.")
	if err := h.loop.markProviderTerminalHandoffPending(context.Background(), job); err != nil {
		t.Fatalf("mark handoff pending: %v", err)
	}
	persistHandoffFileOnlyFromJob(t, h, job, createdAt)
	return job
}

// persistHandoffFileOnlyFromJob publishes a job's trusted handoff file and
// content, then interrupts the SQLite insert, as a crash between them would.
func persistHandoffFileOnlyFromJob(t *testing.T, h terminalHandoffHarness, job asyncExecutionResult, createdAt string) {
	t.Helper()
	observedAt, err := time.Parse(time.RFC3339Nano, createdAt)
	if err != nil {
		t.Fatalf("parse handoff time: %v", err)
	}
	previous := h.loop.now
	h.loop.now = func() time.Time { return observedAt }
	defer func() { h.loop.now = previous }()
	mustExec(t, h.db, `CREATE TRIGGER interrupt_file_only_handoff BEFORE INSERT ON provider_terminal_handoffs BEGIN SELECT RAISE(ABORT,'simulated crash before DB handoff'); END`)
	defer mustExec(t, h.db, `DROP TRIGGER interrupt_file_only_handoff`)
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err == nil {
		t.Fatal("expected the interrupted SQLite handoff to fail")
	}
}

func TestProviderTerminalHandoffFileCleanupReplayRemovesOrphanAndClearsDebt(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	h.persistHandoffFileOnly(t, invocation, 1, "2026-03-01T12:00:03Z")
	mustExec(t, h.db, `UPDATE provider_invocations SET invocation_state = 'settled_failed', settled_at = '2026-03-01T12:00:04Z' WHERE provider_invocation_id = '`+invocation.ProviderInvocationID+`'`)
	if err := h.store.MarkProviderTerminalHandoffFileCleanupPending(context.Background(), invocation.ProviderInvocationID, "2026-03-01T12:00:04Z"); err != nil {
		t.Fatalf("mark terminal handoff file cleanup pending: %v", err)
	}
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 5, 0, time.UTC) }

	if admitted := runMaintenanceScan(t, h.loop, h.loop.scheduleProviderContentCleanups); admitted != 1 {
		t.Fatalf("recover handoff file cleanup: admitted=%d, want 1", admitted)
	}
	if _, found, readErr := h.fsStore.ReadProviderTerminalHandoff(invocation.ProviderInvocationID); readErr != nil || found {
		t.Fatalf("orphan handoff file remains: found=%t err=%v", found, readErr)
	}
	candidates, err := h.store.ListProviderTerminalHandoffFileCleanupCandidates(context.Background(), "", 1)
	if err != nil || len(candidates) != 0 {
		t.Fatalf("cleanup debt remains after exact file removal: candidates=%#v err=%v", candidates, err)
	}
}

func (h terminalHandoffHarness) baseHandoffJob(invocation executionstore.ProviderInvocation, index int) asyncExecutionResult {
	owner := fmt.Sprintf("handoff-worker-%03d", index)
	return asyncExecutionResult{
		run:                     runSnapshot{RunID: invocation.RunID, RunStatus: "running"},
		node:                    nodeDefinition{NodeID: "implementation", RequiredRole: "builder", NodeClass: "delegated_execution"},
		attempt:                 nodeAttempt{NodeRunID: invocation.NodeRunID, NodeID: "implementation", Attempt: index, RequiredRole: "builder", AgentID: "agent_terminal_handoff", ExecutionMode: executionstore.ExecutionModeProviderBacked, CompletionMode: executionstore.ProviderCompletionModeServerResponse, LeaseOwner: owner, LeaseVersion: 1},
		attemptID:               invocation.AttemptID,
		providerInvocationID:    invocation.ProviderInvocationID,
		providerInvocationAt:    terminalHandoffFixtureNow,
		completionMode:          executionstore.ProviderCompletionModeServerResponse,
		expectedLeaseOwner:      owner,
		expectedLeaseVersion:    1,
		expectedLeaseExpiresAt:  "2026-03-01T12:10:00Z",
		providerLeaseDuration:   10 * time.Minute,
		model:                   "test-model",
		occurredAt:              terminalHandoffFixtureNow,
		providerDiagnosticsJSON: `{}`,
	}
}

func TestProviderTerminalHandoffPublicationFailurePreventsSQLiteInsert(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	h.configureSuccessfulHandoff(t, &job, "Builder complete.")

	handoffsPath := filepath.Join(h.runtimeDir, "provider-completion", "handoffs")
	if err := os.MkdirAll(filepath.Dir(handoffsPath), 0o700); err != nil {
		t.Fatalf("create provider completion root: %v", err)
	}
	if err := os.WriteFile(handoffsPath, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("block handoff directory creation: %v", err)
	}
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err == nil {
		t.Fatal("expected trusted handoff publication failure")
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("failed file publication left %d SQLite handoff rows", count)
	}
}

func TestProviderTerminalHandoffFileBeforeSQLiteReplaySettlesAfterLeaseExpiry(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 4, 0, time.UTC) }
	invocation := h.addInvocation(t, 1)
	h.persistHandoffFileOnly(t, invocation, 1, "2026-03-01T12:00:04Z")
	mustExec(t, h.db, fmt.Sprintf(`UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:00:05Z' WHERE attempt_id = %q`, invocation.AttemptID))
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("file-only handoff created %d SQLite rows before replay", count)
	}
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }

	replayStartupHandoffsThroughMaintenance(t, h)
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeSuccess {
		t.Fatalf("file-only handoff settlement found=%t settlement=%#v err=%v", found, settlement, err)
	}
	attempt, found, err := h.store.GetAttempt(context.Background(), invocation.AttemptID)
	if err != nil || !found || attempt.State != "committed_success" {
		t.Fatalf("file-only handoff attempt found=%t attempt=%#v err=%v", found, attempt, err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("settled file-only handoff left %d SQLite rows", count)
	}
	if _, err := os.Stat(providerTerminalHandoffTestPath(h.runtimeDir, invocation.ProviderInvocationID)); !os.IsNotExist(err) {
		t.Fatalf("replayed handoff file remains: %v", err)
	}
}

func TestProviderTerminalHandoffFileRecoveryFencesLeaseLineageAndExpiry(t *testing.T) {
	for _, tc := range []struct {
		name   string
		update string
	}{
		{name: "owner changed", update: `UPDATE attempt_executions SET lease_owner = 'replacement-worker' WHERE attempt_id = 'run_terminal_handoff:implementation:1'`},
		{name: "version changed", update: `UPDATE attempt_executions SET lease_version = lease_version + 1 WHERE attempt_id = 'run_terminal_handoff:implementation:1'`},
		{name: "observation after durable expiry", update: `UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:00:03Z' WHERE attempt_id = 'run_terminal_handoff:implementation:1'`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTerminalHandoffHarness(t)
			h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 4, 0, time.UTC) }
			invocation := h.addInvocation(t, 1)
			h.persistHandoffFileOnly(t, invocation, 1, "2026-03-01T12:00:04Z")
			mustExec(t, h.db, tc.update)
			h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }

			candidates, err := h.store.ListProviderTerminalHandoffFileRecoveryCandidates(context.Background(), "", 1)
			if err != nil || len(candidates) != 1 {
				t.Fatalf("file replay candidates=%d err=%v, want 1", len(candidates), err)
			}
			if err := h.loop.recoverProviderTerminalHandoffFile(context.Background(), candidates[0]); err == nil {
				t.Fatal("expected lease-fenced file replay to fail")
			}
			if _, err := os.Stat(providerTerminalHandoffTestPath(h.runtimeDir, invocation.ProviderInvocationID)); err != nil {
				t.Fatalf("fenced handoff file was not retained: %v", err)
			}
			if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
				t.Fatalf("fenced file replay persisted %d SQLite rows", count)
			}
			if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID); err != nil || found {
				t.Fatalf("fenced file replay created a settlement: found=%t err=%v", found, err)
			}
		})
	}
}

func TestProviderTerminalHandoffChangedFileReplayConflictsAndRetainsOriginal(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 2, 0, time.UTC) }
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	h.configureSuccessfulHandoff(t, &job, "Original terminal response.")
	mustExec(t, h.db, `CREATE TRIGGER fail_terminal_handoff_insert BEFORE INSERT ON provider_terminal_handoffs BEGIN SELECT RAISE(FAIL, 'forced handoff insert failure'); END`)
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err == nil {
		t.Fatal("expected initial SQLite handoff failure")
	}
	handoffPath := providerTerminalHandoffTestPath(h.runtimeDir, invocation.ProviderInvocationID)
	original, err := os.ReadFile(handoffPath)
	if err != nil {
		t.Fatalf("read original trusted handoff: %v", err)
	}
	job.tokens.TotalTokens++
	if err := h.loop.persistProviderTerminalHandoff(context.Background(), &job); err == nil || !strings.Contains(err.Error(), "replay conflicts") {
		t.Fatalf("changed trusted handoff replay error=%v, want conflict", err)
	}
	after, err := os.ReadFile(handoffPath)
	if err != nil || string(after) != string(original) {
		t.Fatalf("changed replay replaced original handoff: err=%v", err)
	}
}

func TestProviderTerminalHandoffMalformedFileFailsClosed(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	h.configureSuccessfulHandoff(t, &job, "Builder complete.")
	if err := h.loop.markProviderTerminalHandoffPending(context.Background(), job); err != nil {
		t.Fatalf("mark handoff pending: %v", err)
	}
	if _, err := h.fsStore.PersistProviderTerminalHandoff(invocation.ProviderInvocationID, []byte(`{"version":"v1","unknown":true}`)); err != nil {
		t.Fatalf("persist malformed handoff fixture: %v", err)
	}

	runtime := &Runtime{orchestrator: h.loop, completionEvery: time.Millisecond}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	defer runtime.stopMaintenance()
	runtime.beginStartupRecovery()
	if err := runtime.recoverDurableExecutionState(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	if caughtUp, err := runtime.replayPendingStartupRecovery(ctx); err != nil || caughtUp || runtime.pendingStartupRecoveryStage() != startupRecoveryStageHandoffs {
		t.Fatalf("malformed file released startup authority gate: caught_up=%t stage=%v err=%v", caughtUp, runtime.pendingStartupRecoveryStage(), err)
	}
	err := runtime.drainMaintenance(ctx)
	if waitErr := h.loop.waitForMaintenance(ctx); waitErr != nil {
		t.Fatal(waitErr)
	}
	var infrastructureErr *providerTerminalHandoffInfrastructureError
	if !errors.As(err, &infrastructureErr) {
		t.Fatalf("malformed handoff error=%v, want fail-closed infrastructure error", err)
	}
	if _, err := os.Stat(providerTerminalHandoffTestPath(h.runtimeDir, invocation.ProviderInvocationID)); err != nil {
		t.Fatalf("malformed trusted handoff was not retained: %v", err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("malformed handoff entered SQLite: rows=%d", count)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID); err != nil || found {
		t.Fatalf("malformed handoff authorized settlement: found=%t err=%v", found, err)
	}
	attempt, found, err := h.store.GetAttempt(context.Background(), invocation.AttemptID)
	if err != nil || !found || attempt.State != "running" {
		t.Fatalf("malformed handoff changed attempt: found=%t attempt=%#v err=%v", found, attempt, err)
	}
}

func TestProviderTerminalHandoffFileCleanupOnlyForTerminalInvocation(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	if _, err := h.fsStore.PersistProviderTerminalHandoff(invocation.ProviderInvocationID, []byte("not-json")); err != nil {
		t.Fatalf("persist terminal cleanup fixture: %v", err)
	}
	mustExec(t, h.db, `UPDATE provider_invocations SET invocation_state = 'settled_failed', settled_at = '2026-03-01T12:00:03Z' WHERE provider_invocation_id = 'pinv_terminal_handoff_001'`)
	candidate, found, err := h.store.GetProviderInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found {
		t.Fatalf("load terminal invocation: found=%t err=%v", found, err)
	}
	if err := h.loop.recoverProviderTerminalHandoffFile(context.Background(), candidate); err != nil {
		t.Fatalf("clean terminal handoff file: %v", err)
	}
	if _, err := os.Stat(providerTerminalHandoffTestPath(h.runtimeDir, invocation.ProviderInvocationID)); !os.IsNotExist(err) {
		t.Fatalf("terminal handoff file remains: %v", err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("terminal cleanup reopened handoff authority: rows=%d", count)
	}
}

func TestProviderTerminalHandoffWireDecoderRejectsUnknownAndTrailingFields(t *testing.T) {
	t.Parallel()
	valid, err := json.Marshal(providerTerminalHandoffWire{
		Version:              providerTerminalHandoffWireVersion,
		ProviderInvocationID: "invocation",
		AttemptID:            "attempt",
		RunID:                "run",
		NodeRunID:            "node-run",
		ExpectedLeaseOwner:   "worker",
		ExpectedLeaseVersion: 1,
		ExecutionPayloadJSON: `{}`,
		CreatedAt:            "2026-03-01T12:00:00Z",
	})
	if err != nil {
		t.Fatalf("marshal valid handoff wire: %v", err)
	}
	for _, raw := range [][]byte{
		[]byte(`{"version":"v1","unknown":true}`),
		append(append([]byte(nil), valid...), []byte(` {}`)...),
	} {
		if _, err := decodeProviderTerminalHandoffWire(raw); err == nil {
			t.Fatalf("expected strict handoff decode rejection for %s", raw)
		}
	}
}

func TestProviderTerminalHandoffSQLiteRowSurvivesFailedConvergence(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.persistHandoffJob(t, invocation, 1)
	mustExec(t, h.db, `CREATE TRIGGER fail_stream_evidence_insert BEFORE INSERT ON provider_completion_evidence BEGIN SELECT RAISE(FAIL, 'forced stream evidence failure'); END`)

	if err := h.loop.convergeProviderTerminalHandoff(context.Background(), mustProviderTerminalHandoff(t, h.store, job.terminalHandoffID)); err == nil {
		t.Fatal("expected terminal handoff convergence failure")
	}
	if _, found, err := h.store.GetProviderTerminalHandoff(context.Background(), job.terminalHandoffID); err != nil || !found {
		t.Fatalf("terminal handoff was not preserved after convergence failure: found=%t err=%v", found, err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_completion_settlements WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("failed convergence created %d settlements", count)
	}
	attempt, found, err := h.store.GetAttempt(context.Background(), invocation.AttemptID)
	if err != nil || !found || attempt.State != "running" {
		t.Fatalf("failed convergence changed attempt: found=%t attempt=%#v err=%v", found, attempt, err)
	}
}

func TestProviderTerminalHandoffSQLiteRowConvergesAfterLeaseExpiry(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 2, 0, time.UTC) }
	invocation := h.addInvocation(t, 1)
	job := h.persistHandoffJob(t, invocation, 1)
	mustExec(t, h.db, fmt.Sprintf(`UPDATE attempt_executions SET lease_expires_at = '2026-03-01T12:00:03Z' WHERE attempt_id = %q`, invocation.AttemptID))
	lateNow := func() time.Time { return time.Date(2026, 3, 1, 12, 10, 0, 0, time.UTC) }
	restarted := &orchestrationLoop{db: h.db, executionStore: h.store, fsStore: h.fsStore, schemas: h.loop.schemas, now: lateNow, sleep: func(time.Duration) {}}

	finalizePendingHandoffsThroughMaintenance(t, restarted)
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeSuccess {
		t.Fatalf("persisted handoff settlement found=%t settlement=%#v err=%v", found, settlement, err)
	}
	if _, found, err := h.store.GetProviderTerminalHandoff(context.Background(), job.terminalHandoffID); err != nil || found {
		t.Fatalf("settled handoff row remains: found=%t err=%v", found, err)
	}
}

func TestStartupReplaysFileOnlyHandoffBeforeLostHandoffFailure(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 2, 0, time.UTC) }
	invocation := h.addInvocation(t, 1)
	h.persistHandoffFileOnly(t, invocation, 1, "2026-03-01T12:00:02Z")
	h.loop.now = func() time.Time { return time.Date(2026, 3, 1, 12, 0, 3, 0, time.UTC) }

	replayStartupHandoffsThroughMaintenance(t, h)
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found {
		t.Fatalf("load startup handoff settlement: found=%t err=%v", found, err)
	}
	if settlement.Outcome != executionstore.ProviderCompletionOutcomeSuccess || settlement.FailureReasonCode != "" {
		t.Fatalf("file-only handoff was settled as lost instead of replayed: %#v", settlement)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_terminal_handoffs WHERE provider_invocation_id = ?`, invocation.ProviderInvocationID); count != 0 {
		t.Fatalf("startup left %d handoff rows after file replay", count)
	}
}

func TestStartupHandoffAuthorityDoesNotWaitForSnapshotFinalization(t *testing.T) {
	for _, items := range []int{smallStartupReplayBudget.maxItems(), smallStartupReplayBudget.maxItems() + 1} {
		t.Run(fmt.Sprintf("items_%d", items), func(t *testing.T) {
			h := newTerminalHandoffHarness(t)
			for index := 1; index <= items; index++ {
				invocation := h.addInvocation(t, index)
				h.persistHandoffJob(t, invocation, index)
			}
			h.loop.handoffPassLimit = smallStartupReplayBudget.batchItems
			runtime := &Runtime{orchestrator: h.loop, replayBudget: smallStartupReplayBudget}
			unlock := h.loop.lockRunWorkspace("run_terminal_handoff")
			deferred, err := runtime.replayStartupProviderTerminalHandoffs(context.Background())
			admitted, admissionErr := h.loop.scheduleProviderTerminalFinalization(context.Background())
			unlock()
			if err != nil || deferred || admissionErr != nil || admitted != 0 {
				t.Fatalf("durable authority scan depended on filesystem finalization: deferred=%t admitted=%d err=%v admission_err=%v", deferred, admitted, err, admissionErr)
			}
			if settled := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_completion_settlements`); settled != 0 {
				t.Fatalf("startup synchronously settled %d handoffs", settled)
			}
			finalizePendingHandoffsThroughMaintenance(t, h.loop)
			if settled := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_completion_settlements`); settled != items {
				t.Fatalf("bounded finalizer settled %d items, want %d", settled, items)
			}
		})
	}
}

// Each handoff is its own unit of work: a malformed one stays pending and
// unsettled for retry, and never blocks another attempt's handoff.
func TestProviderTerminalHandoffMalformedSQLitePayloadStaysPendingWithoutBlockingOthers(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	first := h.addInvocation(t, 1)
	second := h.addInvocation(t, 2)
	firstJob := h.persistHandoffJob(t, first, 1)
	h.persistHandoffJob(t, second, 2)
	mustExec(t, h.db, fmt.Sprintf(`UPDATE provider_terminal_handoffs SET payload_json = '{' WHERE handoff_id = %q`, firstJob.terminalHandoffID))

	for range 2 {
		runMaintenanceScan(t, h.loop, h.loop.scheduleProviderTerminalFinalization)
	}
	if _, found, err := h.store.GetProviderTerminalHandoff(context.Background(), firstJob.terminalHandoffID); err != nil || !found {
		t.Fatalf("malformed handoff was not kept for retry: found=%t err=%v", found, err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), first.ProviderInvocationID); err != nil || found {
		t.Fatalf("malformed handoff was settled: found=%t err=%v", found, err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), second.ProviderInvocationID); err != nil || !found {
		t.Fatalf("malformed handoff blocked another attempt's settlement: found=%t err=%v", found, err)
	}
}

func TestTerminalHandoffPassLimitDefaultsToOneHundredTwentyEight(t *testing.T) {
	if got := (&orchestrationLoop{}).terminalHandoffPassLimit(); got != 128 {
		t.Fatalf("terminal handoff pass limit=%d, want 128", got)
	}
}

func TestProviderTerminalFinalizationPassScansAtMostItsLimit(t *testing.T) {
	const limit = 3
	h := newTerminalHandoffHarness(t)
	h.loop.handoffPassLimit = limit
	invocations := make([]executionstore.ProviderInvocation, 0, limit+1)
	for index := 1; index <= limit+1; index++ {
		invocation := h.addInvocation(t, index)
		h.persistHandoffJob(t, invocation, index)
		invocations = append(invocations, invocation)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	if _, err := h.loop.scheduleProviderTerminalFinalization(ctx); err != nil {
		t.Fatalf("schedule terminal finalization: %v", err)
	}
	if err := h.loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	if want := invocations[limit-1].ProviderInvocationID; h.loop.terminalHandoffCursor != want {
		t.Fatalf("one pass scanned to %q, want it to stop at %q", h.loop.terminalHandoffCursor, want)
	}
	finalizePendingHandoffsThroughMaintenance(t, h.loop)
	if settled := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_completion_settlements`); settled != limit+1 {
		t.Fatalf("bounded passes settled %d handoffs, want %d", settled, limit+1)
	}
}

func TestStartupReplayBoundsPendingProviderCommandGuardianIngestion(t *testing.T) {
	for _, tc := range []struct {
		name     string
		items    int
		deferred bool
	}{
		{name: "exact budget", items: smallStartupReplayBudget.maxItems()},
		{name: "one item overflow", items: smallStartupReplayBudget.maxItems() + 1, deferred: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTerminalHandoffHarness(t)
			h.loop.guardianRuntimeRoot = h.runtimeDir
			for index := 1; index <= tc.items; index++ {
				h.addPendingGuardEvidence(t, index)
			}

			deferred, err := (&Runtime{orchestrator: h.loop, replayBudget: smallStartupReplayBudget}).replayStartupProviderCommandGuardians(context.Background())
			if err != nil {
				t.Fatalf("replay pending command guardians: %v", err)
			}
			if deferred != tc.deferred {
				t.Fatalf("deferred=%t, want %t", deferred, tc.deferred)
			}
			quiescent := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_process_guards WHERE lifecycle = 'quiescent'`)
			want := min(tc.items, smallStartupReplayBudget.maxItems())
			if quiescent != want {
				t.Fatalf("startup ingested %d guards, want %d", quiescent, want)
			}
			if deferred {
				if err := h.loop.ingestPendingProviderCommandGuardians(context.Background()); err != nil {
					t.Fatalf("normal command guardian loop did not continue deferred work: %v", err)
				}
				quiescent = countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_process_guards WHERE lifecycle = 'quiescent'`)
				if quiescent != tc.items {
					t.Fatalf("normal command guardian loop ingested %d guards, want %d", quiescent, tc.items)
				}
			}
		})
	}
}

func TestReplayMarksCleanupCompleteForQuiescentProviderGuardWithMissingEvidence(t *testing.T) {
	ctx := context.Background()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	guardID, _, evidencePath := h.persistPendingProviderGuardQuiescence(t, 1)
	if err := os.Remove(evidencePath); err != nil {
		t.Fatalf("remove already-ingested guardian evidence: %v", err)
	}
	assertProviderGuardCleanupState(t, h, guardID, "quiescent", true)

	pass, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, false)
	if err != nil || pass.Visited != 1 || pass.NextCursor != guardID {
		t.Fatalf("replay missing quiescent evidence: pass=%#v err=%v", pass, err)
	}
	assertProviderGuardCleanupState(t, h, guardID, "quiescent", false)
}

func TestProviderCommandGuardianReplayRequiresDurableProofAndMatchingEvidence(t *testing.T) {
	for _, tc := range []struct {
		name        string
		quiescent   bool
		replacement bool
	}{
		{name: "acknowledged missing"},
		{name: "quiescent corrupt", quiescent: true},
		{name: "quiescent replaced", quiescent: true, replacement: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			h := newTerminalHandoffHarness(t)
			h.loop.guardianRuntimeRoot = h.runtimeDir
			h.addPendingGuardEvidence(t, 1)
			const guardID = "guard_terminal_handoff_001"
			if tc.quiescent {
				_, _, evidencePath := h.persistPendingProviderGuardQuiescence(t, 1)
				payload := []byte(`{"type":"result","unexpected":true}`)
				if tc.replacement {
					replaced, err := json.Marshal(struct {
						Type   string                 `json:"type"`
						Result processguardian.Result `json:"result"`
					}{Type: "result", Result: processguardian.Result{Ownership: processguardian.Ownership{GuardID: guardID}, Quiescent: true, FailureText: "replaced evidence"}})
					if err != nil {
						t.Fatalf("marshal replacement evidence: %v", err)
					}
					payload = replaced
				}
				if err := os.WriteFile(evidencePath, payload, 0o600); err != nil {
					t.Fatalf("replace provider guard evidence: %v", err)
				}
			} else if err := os.Remove(providerGuardEvidencePath(h.runtimeDir, guardID)); err != nil {
				t.Fatalf("remove acknowledged guardian evidence: %v", err)
			}

			if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, false); err != nil {
				t.Fatalf("replay untrusted provider guard evidence: %v", err)
			}
			wantLifecycle := "acknowledged"
			if tc.quiescent {
				wantLifecycle = "quiescent"
			}
			assertProviderGuardCleanupState(t, h, guardID, wantLifecycle, true)
		})
	}
}

func TestProviderCommandGuardianCleanupAcceptsConcurrentEvidenceRemoval(t *testing.T) {
	ctx := context.Background()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	guardID, evidence, evidencePath := h.persistPendingProviderGuardQuiescence(t, 1)
	if err := os.Remove(evidencePath); err != nil {
		t.Fatalf("remove evidence after replay read: %v", err)
	}

	h.loop.removeAndMarkProviderCommandGuardianEvidenceCleaned(ctx, guardID, evidence)
	assertProviderGuardCleanupState(t, h, guardID, "quiescent", false)
}

func TestProviderCommandGuardianCleanupMarkerFailureIsRetryable(t *testing.T) {
	ctx := context.Background()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	guardID, _, evidencePath := h.persistPendingProviderGuardQuiescence(t, 1)
	if err := os.Remove(evidencePath); err != nil {
		t.Fatalf("remove already-ingested guardian evidence: %v", err)
	}
	mustExec(t, h.db, `CREATE TRIGGER fail_provider_guard_cleanup_marker BEFORE UPDATE OF evidence_cleaned_at ON provider_process_guards WHEN NEW.guard_id = 'guard_terminal_handoff_001' BEGIN SELECT RAISE(ABORT, 'cleanup marker unavailable'); END`)
	if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, false); err != nil {
		t.Fatalf("cleanup marker failure turned durable quiescence into replay failure: %v", err)
	}
	assertProviderGuardCleanupState(t, h, guardID, "quiescent", true)
	mustExec(t, h.db, `DROP TRIGGER fail_provider_guard_cleanup_marker`)
	if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, false); err != nil {
		t.Fatalf("retry provider guard cleanup marker: %v", err)
	}
	assertProviderGuardCleanupState(t, h, guardID, "quiescent", false)
}

// stopOrphanedCommandStub stands in for processguardian.StopOrphanedCommand.
// When stopped says the guardian is gone and the command stopped, it returns a
// proof shaped like the real one. It counts its calls.
func stopOrphanedCommandStub(t *testing.T, stopped func(processguardian.Ownership) bool) (func(processguardian.Ownership, time.Duration, time.Duration) (processguardian.Result, bool, error), *int) {
	calls := 0
	return func(ownership processguardian.Ownership, _, _ time.Duration) (processguardian.Result, bool, error) {
		calls++
		if !stopped(ownership) {
			return processguardian.Result{}, false, nil
		}
		result := processguardian.Result{Ownership: ownership, Forced: true, Quiescent: true, FailureCode: processguardian.FailureGuardianLost, FailureText: "guardian lost"}
		evidence, err := json.Marshal(struct {
			Type   string                 `json:"type"`
			Result processguardian.Result `json:"result"`
		}{Type: "result", Result: result})
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(evidence)
		result.EvidenceSHA256, result.EvidenceJSON = hex.EncodeToString(sum[:]), string(evidence)
		return result, true, nil
	}, &calls
}

// A command whose guardian was lost together with Kingdom is stopped by Kingdom
// when it starts again. Kingdom's own proof then closes the guard and the
// command's claim, and a pending cancellation goes on to its workspace step.
func TestOrphanedCommandIsClosedWithKingdomsProof(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*testing.T, string)
	}{
		{name: "missing evidence", mutate: func(t *testing.T, path string) {
			t.Helper()
			if err := os.Remove(path); err != nil {
				t.Fatalf("remove guardian evidence: %v", err)
			}
		}},
		{name: "corrupt evidence", mutate: func(t *testing.T, path string) {
			t.Helper()
			if err := os.WriteFile(path, []byte(`{"type":"result","unexpected":true}`), 0o600); err != nil {
				t.Fatalf("corrupt guardian evidence: %v", err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newTerminalHandoffHarness(t)
			h.loop.guardianRuntimeRoot = h.runtimeDir
			h.addPendingGuardEvidence(t, 1)
			const attemptID = "run_terminal_handoff:implementation:1"
			const guardID = "guard_terminal_handoff_001"
			evidencePath := providerGuardEvidencePath(h.runtimeDir, guardID)
			guardianProof, err := os.ReadFile(evidencePath)
			if err != nil {
				t.Fatal(err)
			}
			tc.mutate(t, evidencePath)
			attemptcancel.Queue(t, h.db, attemptcancel.Request{ID: "cancel_orphaned", AttemptID: attemptID, ReasonCode: "agent_unresponsive", At: "2026-03-01T12:00:02Z"})
			mustExec(t, h.db, `UPDATE attempt_cancel_outbox SET handoff_state = 'awaiting_quiescence' WHERE cancel_outbox_id = 'cancel_orphaned'`)
			var stops *int
			h.loop.stopOrphanedCommand, stops = stopOrphanedCommandStub(t, func(processguardian.Ownership) bool { return true })

			result, err := h.loop.ingestPendingProviderCommandGuardiansPass(context.Background(), "", 1, true)
			if err != nil || result.Blocked || result.Visited != 1 || *stops != 1 {
				t.Fatalf("recover orphaned command: result=%#v stops=%d err=%v", result, *stops, err)
			}
			var lifecycle, failureCode string
			if err := h.db.QueryRow(`SELECT lifecycle, failure_code FROM provider_process_guards WHERE guard_id = ?`, guardID).Scan(&lifecycle, &failureCode); err != nil {
				t.Fatal(err)
			}
			if lifecycle != "quiescent" || failureCode != processguardian.FailureGuardianLost {
				t.Fatalf("orphaned guard: lifecycle=%q failure=%q", lifecycle, failureCode)
			}
			if pending := countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_command_calls WHERE guard_id IS NULL AND completed_at IS NULL AND aborted_at IS NULL`); pending != 0 {
				t.Fatalf("the orphaned command's claim is still open: %d", pending)
			}
			assertCancellationHandoff(t, h, attemptID, "pending", "awaiting_workspace_quiescence")

			// A guardian's proof that arrives after Kingdom closed the command,
			// like a damaged one, can no longer close it and is cleaned up.
			if _, err := os.Stat(evidencePath); os.IsNotExist(err) {
				if err := os.WriteFile(evidencePath, guardianProof, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(context.Background(), "", 1, false); err != nil {
				t.Fatal(err)
			}
			assertProviderGuardCleanupState(t, h, guardID, "quiescent", false)
			if _, err := os.Stat(evidencePath); !os.IsNotExist(err) {
				t.Fatalf("the stale evidence file is still there: %v", err)
			}
		})
	}
}

// When only Kingdom was killed, the guardian stopped the command and left its
// proof. The restart takes it, which also completes the command's claim that
// Kingdom's bridge could not, so the attempt is released.
func TestGuardianProofTakenAfterRestartReleasesItsLostAttempt(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	h.loop.stopOrphanedCommand, _ = stopOrphanedCommandStub(t, func(processguardian.Ownership) bool {
		t.Fatal("a command with its guardian's proof was stopped")
		return false
	})
	ctx := context.Background()
	if result, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, true); err != nil || result.Blocked {
		t.Fatalf("take the guardian's proof: result=%#v err=%v", result, err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatalf("settle the lost attempt: %v", err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, "pinv_terminal_handoff_001")
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeFailed {
		t.Fatalf("lost attempt settlement: found=%t settlement=%#v err=%v", found, settlement, err)
	}
}

// A guardian publishes its proof before it exits. If it did so while Kingdom
// was making sure it was gone, its own proof closes the command.
func TestGuardianProofPublishedDuringOrphanCheckWins(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	const guardID = "guard_terminal_handoff_001"
	evidencePath := providerGuardEvidencePath(h.runtimeDir, guardID)
	guardianProof, err := os.ReadFile(evidencePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(evidencePath); err != nil {
		t.Fatal(err)
	}
	stop, _ := stopOrphanedCommandStub(t, func(processguardian.Ownership) bool { return true })
	h.loop.stopOrphanedCommand = func(ownership processguardian.Ownership, grace, force time.Duration) (processguardian.Result, bool, error) {
		if err := os.WriteFile(evidencePath, guardianProof, 0o600); err != nil {
			t.Fatal(err)
		}
		return stop(ownership, grace, force)
	}
	ctx := context.Background()
	if result, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, true); err != nil || !result.Blocked {
		t.Fatalf("first pass: result=%#v err=%v", result, err)
	}
	if result, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, true); err != nil || result.Blocked {
		t.Fatalf("second pass: result=%#v err=%v", result, err)
	}
	var failureCode string
	if err := h.db.QueryRow(`SELECT failure_code FROM provider_process_guards WHERE guard_id = ? AND lifecycle = 'quiescent'`, guardID).Scan(&failureCode); err != nil || failureCode == processguardian.FailureGuardianLost {
		t.Fatalf("the guardian's own proof did not close the command: failure=%q err=%v", failureCode, err)
	}
	assertProviderGuardCleanupState(t, h, guardID, "quiescent", false)
}

// After both Kingdom and the guardian were killed, the attempt settles like
// any request whose answer was lost, instead of staying blocked for good.
func TestOrphanedCommandReleasesItsLostAttempt(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.addPendingGuardEvidence(t, 1)
	if err := os.Remove(providerGuardEvidencePath(h.runtimeDir, "guard_terminal_handoff_001")); err != nil {
		t.Fatal(err)
	}
	h.loop.stopOrphanedCommand, _ = stopOrphanedCommandStub(t, func(processguardian.Ownership) bool { return true })
	ctx := context.Background()
	if _, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", 1, true); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatalf("settle the lost attempt: %v", err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, "pinv_terminal_handoff_001")
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeFailed {
		t.Fatalf("lost attempt settlement: found=%t settlement=%#v err=%v", found, settlement, err)
	}
}

// Kingdom stops only commands that nobody else owns: not one whose guardian
// still runs, which stops it and leaves its own proof, and not one whose
// guardian dies under the running Kingdom, which the runner stops itself.
func TestOrphanedCommandRecoveryLeavesOwnedCommandsAlone(t *testing.T) {
	for _, tc := range []struct {
		name        string
		startup     bool
		wantBlocked bool
		wantStops   int
	}{
		{name: "guardian still running at startup", startup: true, wantBlocked: true, wantStops: 1},
		{name: "pass after startup", wantStops: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newTerminalHandoffHarness(t)
			h.loop.guardianRuntimeRoot = h.runtimeDir
			h.addPendingGuardEvidence(t, 1)
			const guardID = "guard_terminal_handoff_001"
			if err := os.Remove(providerGuardEvidencePath(h.runtimeDir, guardID)); err != nil {
				t.Fatal(err)
			}
			var stops *int
			h.loop.stopOrphanedCommand, stops = stopOrphanedCommandStub(t, func(processguardian.Ownership) bool { return !tc.startup })
			result, err := h.loop.ingestPendingProviderCommandGuardiansPass(context.Background(), "", 1, tc.startup)
			if err != nil || result.Blocked != tc.wantBlocked || *stops != tc.wantStops {
				t.Fatalf("owned command: result=%#v stops=%d err=%v", result, *stops, err)
			}
			assertProviderGuardCleanupState(t, h, guardID, "acknowledged", true)
		})
	}
}

func TestGuardRecoveryPassFailureRetainsFailedCursorForNormalAndDeferredStartup(t *testing.T) {
	type recoveryPass struct {
		name     string
		seed     func(*testing.T, terminalHandoffHarness)
		arm      func(*testing.T, terminalHandoffHarness)
		drop     func(*testing.T, terminalHandoffHarness)
		normal   func(context.Context, terminalHandoffHarness) (string, error)
		deferred func(*Runtime) startupRecoveryStage
		cursor   func(*Runtime, terminalHandoffHarness) string
		count    func(*testing.T, terminalHandoffHarness) int
	}

	guardArm := func(t *testing.T, h terminalHandoffHarness) {
		t.Helper()
		mustExec(t, h.db, `CREATE TRIGGER fail_recovery_guard BEFORE UPDATE ON provider_process_guards WHEN NEW.guard_id = 'guard_terminal_handoff_001' AND NEW.lifecycle = 'quiescent' BEGIN SELECT RAISE(FAIL, 'forced fail_recovery_guard failure'); END`)
	}
	guardDrop := func(t *testing.T, h terminalHandoffHarness) {
		t.Helper()
		mustExec(t, h.db, `DROP TRIGGER fail_recovery_guard`)
	}
	for _, tc := range []recoveryPass{
		{
			name: "provider guard",
			seed: func(t *testing.T, h terminalHandoffHarness) {
				h.loop.guardianRuntimeRoot = h.runtimeDir
				h.addPendingGuardEvidence(t, 1)
				h.addPendingGuardEvidence(t, 2)
			},
			arm:  guardArm,
			drop: guardDrop,
			normal: func(ctx context.Context, h terminalHandoffHarness) (string, error) {
				pass, err := h.loop.ingestPendingProviderCommandGuardiansPass(ctx, "", providerCommandGuardianPassLimit, false)
				return pass.NextCursor, err
			},
			deferred: func(rt *Runtime) startupRecoveryStage {
				rt.setStartupRecoveryPending(true, true, true)
				return startupRecoveryStageGuards
			},
			cursor: func(rt *Runtime, _ terminalHandoffHarness) string { return rt.startupGuardCursor },
			count: func(t *testing.T, h terminalHandoffHarness) int {
				return countTestRows(t, h.db, `SELECT COUNT(1) FROM provider_process_guards WHERE lifecycle = 'quiescent'`)
			},
		},
	} {
		t.Run(tc.name+" normal", func(t *testing.T) {
			h := newTerminalHandoffHarness(t)
			tc.seed(t, h)
			tc.arm(t, h)
			cursor, err := tc.normal(context.Background(), h)
			if err == nil {
				t.Fatal("expected injected recovery failure")
			}
			if cursor != "" || tc.count(t, h) != 0 {
				t.Fatalf("failed pass advanced cursor=%q or processed later items=%d", cursor, tc.count(t, h))
			}
			tc.drop(t, h)
			if _, err := tc.normal(context.Background(), h); err != nil {
				t.Fatalf("retry recovery pass: %v", err)
			}
			if got := tc.count(t, h); got != 2 {
				t.Fatalf("retry did not resume at failed ID: processed=%d, want 2", got)
			}
		})

		t.Run(tc.name+" deferred startup", func(t *testing.T) {
			h := newTerminalHandoffHarness(t)
			tc.seed(t, h)
			rt := &Runtime{orchestrator: h.loop}
			rt.beginStartupRecovery()
			stage := tc.deferred(rt)
			tc.arm(t, h)
			caughtUp, err := rt.replayPendingStartupRecovery(context.Background())
			if err == nil {
				t.Fatal("expected injected deferred startup recovery failure")
			}
			if caughtUp || rt.pendingStartupRecoveryStage() != stage || rt.startupRecoveryIsOpen() || tc.cursor(rt, h) != "" || tc.count(t, h) != 0 {
				t.Fatalf("failed startup pass bypassed its cursor or gate: caught_up=%t stage=%d open=%t cursor=%q processed=%d", caughtUp, rt.pendingStartupRecoveryStage(), rt.startupRecoveryIsOpen(), tc.cursor(rt, h), tc.count(t, h))
			}
			tc.drop(t, h)
			if _, err := rt.replayPendingStartupRecovery(context.Background()); err != nil {
				t.Fatalf("retry deferred startup recovery: %v", err)
			}
			if got := tc.count(t, h); got != 2 {
				t.Fatalf("deferred retry did not resume at failed ID: processed=%d, want 2", got)
			}
		})
	}
}

func (h terminalHandoffHarness) persistPendingProviderGuardQuiescence(t *testing.T, index int) (string, string, string) {
	t.Helper()
	guardID := fmt.Sprintf("guard_terminal_handoff_%03d", index)
	result, digest, evidence, err := processguardian.ReadQuiescenceEvidence(h.runtimeDir, guardID)
	if err != nil {
		t.Fatalf("read provider guard evidence before ingest: %v", err)
	}
	quiescentAt := "2026-03-01T12:00:04Z"
	_, err = h.store.IngestProviderCommandGuardianQuiescence(context.Background(), executionstore.IngestProviderCommandGuardianQuiescenceRequest{
		GuardID: guardID, ProviderInvocationID: fmt.Sprintf("pinv_terminal_handoff_%03d", index),
		AttemptID: fmt.Sprintf("run_terminal_handoff:implementation:%d", index), RunID: "run_terminal_handoff",
		NodeRunID: fmt.Sprintf("nr_terminal_handoff_%03d", index), Platform: result.Platform,
		GuardianPID: int64(result.GuardianPID), GuardianIdentityToken: result.GuardianIdentityToken,
		ChildPID: int64(result.ChildPID), ChildIdentityToken: result.ChildIdentityToken, TreeID: strconv.Itoa(result.TreeID),
		TreeIdentityToken: result.TreeIdentityToken, QuiescenceCapability: result.QuiescenceCapability,
		ExitedAt: quiescentAt, QuiescentAt: quiescentAt, ExitCode: int64(result.ExitCode), ExitSignal: int64(result.ExitSignal),
		TerminationForced: result.Forced, FailureCode: result.FailureCode, FailureText: result.FailureText,
		EvidenceSHA256: digest, EvidenceJSON: evidence,
	})
	if err != nil {
		t.Fatalf("ingest provider guard evidence: %v", err)
	}
	return guardID, evidence, providerGuardEvidencePath(h.runtimeDir, guardID)
}

func providerGuardEvidencePath(runtimeRoot, guardID string) string {
	name := sha256.Sum256([]byte(guardID))
	return filepath.Join(runtimeRoot, "provider-process-guards", "quiescence", fmt.Sprintf("%x.json", name[:]))
}

func assertProviderGuardCleanupState(t *testing.T, h terminalHandoffHarness, guardID, wantLifecycle string, wantPending bool) {
	t.Helper()
	var lifecycle string
	var cleanedAt sql.NullString
	if err := h.db.QueryRow(`SELECT lifecycle, evidence_cleaned_at FROM provider_process_guards WHERE guard_id = ?`, guardID).Scan(&lifecycle, &cleanedAt); err != nil {
		t.Fatalf("load provider guard cleanup state: %v", err)
	}
	if lifecycle != wantLifecycle {
		t.Fatalf("provider guard lifecycle=%q, want %q", lifecycle, wantLifecycle)
	}
	markerPending := !cleanedAt.Valid
	if markerPending != wantPending {
		t.Fatalf("unexpected provider guard cleanup state: lifecycle=%q want=%q marker_valid=%t pending=%t", lifecycle, wantLifecycle, cleanedAt.Valid, markerPending)
	}
	pending, err := h.store.ListPendingProviderCommandGuardians(context.Background(), "", 2)
	if err != nil {
		t.Fatalf("list provider guards after cleanup replay: %v", err)
	}
	found := false
	for _, guard := range pending {
		if guard.GuardID == guardID {
			found = true
			break
		}
	}
	if found != wantPending {
		t.Fatalf("provider guard pending=%t, want %t (rows=%#v)", found, wantPending, pending)
	}
}

func (h terminalHandoffHarness) addPendingGuardEvidence(t *testing.T, index int) {
	t.Helper()
	h.endCommand(t, h.addInvocation(t, index), index, processguardian.Result{})
}

// endCommand claims the invocation's first command and leaves the guardian's
// evidence that it stopped, with the given ending.
func (h terminalHandoffHarness) endCommand(t *testing.T, invocation executionstore.ProviderInvocation, index int, result processguardian.Result) providerrequest.CommandClaim {
	t.Helper()
	job := h.baseHandoffJob(invocation, index)
	claim := h.requests.claimCommand(t, invocation.ProviderInvocationID)
	guardID := fmt.Sprintf("guard_terminal_handoff_%03d", index)
	ownership := processguardian.Ownership{
		GuardID: guardID, GuardianPID: index + 1000, GuardianIdentityToken: fmt.Sprintf("guardian-%03d", index),
		ChildPID: index + 2000, ChildIdentityToken: fmt.Sprintf("child-%03d", index), TreeID: index + 2000,
		TreeIdentityToken: fmt.Sprintf("tree-%03d", index), Platform: "unix_process_group", QuiescenceCapability: fmt.Sprintf("guardian-quiescence-%03d", index),
	}
	if _, err := h.store.AcknowledgeProviderCommandGuardian(context.Background(), executionstore.AcknowledgeProviderCommandGuardianRequest{
		GuardID: ownership.GuardID, ProviderInvocationID: invocation.ProviderInvocationID, AttemptID: invocation.AttemptID, RunID: invocation.RunID, NodeRunID: invocation.NodeRunID,
		CommandOrdinal: 1, Platform: ownership.Platform, GuardianPID: int64(ownership.GuardianPID), GuardianIdentityToken: ownership.GuardianIdentityToken,
		ChildPID: int64(ownership.ChildPID), ChildIdentityToken: ownership.ChildIdentityToken, TreeID: strconv.Itoa(ownership.TreeID), TreeIdentityToken: ownership.TreeIdentityToken,
		QuiescenceCapability: ownership.QuiescenceCapability, ExpectedLeaseOwner: job.expectedLeaseOwner, ExpectedLeaseVersion: job.expectedLeaseVersion,
		StartedAt: "2026-03-01T11:59:59Z", AcknowledgedAt: "2026-03-01T11:59:59Z",
	}); err != nil {
		t.Fatalf("acknowledge pending command guardian: %v", err)
	}
	result.Ownership, result.Quiescent = ownership, true
	evidence, err := json.Marshal(struct {
		Type   string                 `json:"type"`
		Result processguardian.Result `json:"result"`
	}{Type: "result", Result: result})
	if err != nil {
		t.Fatalf("marshal command guardian evidence: %v", err)
	}
	evidenceDir := filepath.Join(h.runtimeDir, "provider-process-guards", "quiescence")
	if err := os.MkdirAll(evidenceDir, 0o700); err != nil {
		t.Fatalf("create command guardian evidence directory: %v", err)
	}
	if err := os.WriteFile(providerGuardEvidencePath(h.runtimeDir, guardID), evidence, 0o600); err != nil {
		t.Fatalf("write command guardian evidence: %v", err)
	}
	observed, _, _, err := processguardian.ReadQuiescenceEvidence(h.runtimeDir, guardID)
	if err != nil {
		t.Fatalf("read command guardian evidence: %v", err)
	}
	if observed.GuardID != guardID || observed.ChildPID != ownership.ChildPID || observed.TreeID != ownership.TreeID || observed.Platform != ownership.Platform || !observed.Quiescent {
		t.Fatalf("command guardian evidence decoded incorrectly: %#v", observed)
	}
	return claim
}

func mustProviderTerminalHandoff(t *testing.T, store *executionstore.Store, handoffID string) executionstore.ProviderTerminalHandoff {
	t.Helper()
	handoff, found, err := store.GetProviderTerminalHandoff(context.Background(), handoffID)
	if err != nil || !found {
		t.Fatalf("load provider terminal handoff: found=%t err=%v", found, err)
	}
	return handoff
}

func providerTerminalHandoffTestPath(runtimeRoot, invocationID string) string {
	sum := sha256.Sum256([]byte(invocationID))
	return filepath.Join(runtimeRoot, "provider-completion", "handoffs", hex.EncodeToString(sum[:])+".json")
}

func countTestRows(t *testing.T, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var count int
	if err := db.QueryRow(query, args...).Scan(&count); err != nil {
		t.Fatalf("count test rows: %v", err)
	}
	return count
}

// Exercise the production asynchronous authority scan before finalization, so
// tests cannot accidentally settle file-only evidence ahead of lost recovery.
func replayStartupHandoffsThroughMaintenance(t *testing.T, h terminalHandoffHarness) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	runtime := &Runtime{orchestrator: h.loop}
	runtime.beginStartupRecovery()
	if err := runtime.recoverDurableExecutionState(ctx); err != nil {
		t.Fatal(err)
	}
	for runtime.startupRecoveryPending() {
		if err := ctx.Err(); err != nil {
			t.Fatal(err)
		}
		if err := h.loop.waitForMaintenance(ctx); err != nil {
			t.Fatal(err)
		}
		if caughtUp, err := runtime.replayPendingStartupRecovery(ctx); err != nil {
			t.Fatal(err)
		} else if caughtUp {
			break
		}
	}
	if err := h.loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	finalizePendingHandoffsThroughMaintenance(t, h.loop)
}

// finalizePendingHandoffsThroughMaintenance runs production finalization
// passes until no handoff is pending. As in a graceful drain, the first
// finalizer failure is recorded and fails the test instead of being retried.
func finalizePendingHandoffsThroughMaintenance(t *testing.T, loop *orchestrationLoop) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	loop.execMu.Lock()
	loop.maintenance.draining, loop.maintenance.drainError = true, nil
	loop.execMu.Unlock()
	defer func() {
		loop.execMu.Lock()
		loop.maintenance.draining = false
		loop.execMu.Unlock()
	}()
	idle := 0
	for {
		pending, err := loop.executionStore.ListPendingProviderTerminalHandoffs(ctx, "", 1)
		if err != nil {
			t.Fatal(err)
		}
		if len(pending) == 0 {
			return
		}
		admitted, err := loop.scheduleProviderTerminalFinalization(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := loop.waitForMaintenance(ctx); err != nil {
			t.Fatal(err)
		}
		loop.execMu.Lock()
		workErr := loop.maintenance.drainError
		loop.execMu.Unlock()
		if workErr != nil {
			t.Fatalf("finalize pending handoff: %v", workErr)
		}
		// A pass after a full page may list nothing before the scan wraps,
		// so only a whole cycle without admission is a failure.
		if admitted > 0 {
			idle = 0
		} else if idle++; idle == 2 {
			t.Fatalf("pending handoff %q was not admitted for finalization", pending[0].HandoffID)
		}
	}
}

func TestTerminalFinalizationFailureRetainsDurableRetryAfterStartupAuthority(t *testing.T) {
	h := newTerminalHandoffHarness(t)
	first := h.addInvocation(t, 1)
	second := h.addInvocation(t, 2)
	h.persistHandoffJob(t, first, 1)
	h.persistHandoffJob(t, second, 2)
	mustExec(t, h.db, `CREATE TRIGGER fail_async_finalization BEFORE INSERT ON provider_completion_settlements WHEN NEW.provider_invocation_id = 'pinv_terminal_handoff_001' BEGIN SELECT RAISE(FAIL, 'forced finalization failure'); END`)
	runtime := &Runtime{orchestrator: h.loop}
	if deferred, err := runtime.replayStartupProviderTerminalHandoffs(context.Background()); err != nil || deferred {
		t.Fatalf("persisted authority was blocked by deferred finalization: deferred=%t err=%v", deferred, err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), testutil.HangTimeout)
	defer cancel()
	if _, err := h.loop.scheduleProviderTerminalFinalization(ctx); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.waitForMaintenance(ctx); err != nil {
		t.Fatal(err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, first.ProviderInvocationID); err != nil || found {
		t.Fatalf("failed finalizer settled first invocation: found=%t err=%v", found, err)
	}
	if pending := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_terminal_handoffs WHERE provider_invocation_id=?`, first.ProviderInvocationID); pending != 1 {
		t.Fatal("failed finalizer lost durable retry record")
	}
	mustExec(t, h.db, `DROP TRIGGER fail_async_finalization`)
	finalizePendingHandoffsThroughMaintenance(t, h.loop)
	if settled := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_completion_settlements`); settled != 2 {
		t.Fatalf("finalization retry settled %d invocations", settled)
	}
}

// The agent answers after its command timed out, and Kingdom stops before it has
// settled the answer. The answer settles at once, also if the run was cancelled
// in the meantime.
func TestAnswerAfterACommandTimeoutSettlesAfterRestart(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancelled=%t", cancelled), func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			h := newTerminalHandoffHarness(t)
			invocation := h.addInvocation(t, 1)
			job := h.runningHandoffJob(t, invocation, 1)
			h.requests.respondWith(responderFunc(func(ctx context.Context, _ opencode.ExecuteRequest) (opencode.ExecuteResponse, error) {
				claim := h.endCommand(t, invocation, 1, processguardian.Result{
					ExitCode: -1, ExitSignal: 15, Forced: true, FailureCode: processguardian.FailureCancelled, FailureText: "guardian owner requested cancellation",
				})
				guardID, _, _ := h.persistPendingProviderGuardQuiescence(t, 1)
				binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
				if err := h.requests.authority.CompleteCommand(ctx, binding.Identity, claim.ID, claim.Digest, guardID, nil); err != nil {
					return opencode.ExecuteResponse{}, err
				}
				input, err := providerexecution.ToolInputDigests(json.RawMessage(`{"command":"true"}`))
				response := opencode.ExecuteResponse{OutputText: "The command timed out, so I checked the files instead."}
				response.StreamObservation.Request = &providerexecution.RequestObservation{Terminal: providerexecution.RequestTerminal{
					Tools: []providerexecution.RequestTool{{ID: "call_fixture_1", MessageID: "msg_fixture_command", Name: "shell", Status: "completed", Input: input}},
				}}
				return response, err
			}))
			response, err := h.requests.provider.Execute(ctx, h.requests.request(job.attemptID, job.providerInvocationID))
			if err != nil {
				t.Fatal(err)
			}
			applyExecuteResponseToAsyncResult(&job, response, nil)
			job.outcome = normalizeExecutionOutcome(job.outcome, nil)
			if err := h.loop.persistProviderTerminalHandoff(ctx, &job); err != nil {
				t.Fatal(err)
			}
			if cancelled {
				mustExec(t, h.db, `INSERT INTO roles (role_id, display_name, can_spawn, created_at) VALUES ('governance', 'Governance', 0, '2026-03-01T12:00:00Z')`)
				terminalizePreparationRun(t, h.loop, invocation.RunID, "cancelled")
			}

			restarted := &orchestrationLoop{db: h.db, executionStore: h.store, fsStore: h.fsStore, schemas: h.loop.schemas, now: h.loop.now, sleep: func(time.Duration) {}}
			finalizePendingHandoffsThroughMaintenance(t, restarted)
			settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID)
			if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeSuccess {
				t.Fatalf("settlement found=%t %#v err=%v", found, settlement, err)
			}
			if pending := countTestRows(t, h.db, `SELECT COUNT(*) FROM provider_terminal_handoffs`); pending != 0 {
				t.Fatal("a settled answer is still retried")
			}
			if !cancelled {
				return
			}
			if processed, err := h.loop.drainAttemptCancelOutbox(ctx); err != nil || processed != 1 {
				t.Fatalf("finish the cancellation: processed=%d err=%v", processed, err)
			}
			assertCancellationHandoff(t, h, invocation.AttemptID, "published", "released")
		})
	}
}

// lostHandoffCandidate is an attempt whose worker ended and fenced its terminal
// handoff, but died before the handoff became durable.
func (h terminalHandoffHarness) lostHandoffCandidate(t *testing.T, index int, answer string) executionstore.ProviderInvocation {
	t.Helper()
	invocation := h.addInvocation(t, index)
	job := h.runningHandoffJob(t, invocation, index)
	if answer != "" {
		h.configureSuccessfulHandoff(t, &job, answer)
	} else {
		binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
		if err := h.requests.authority.CloseAdmission(context.Background(), binding.Identity); err != nil {
			t.Fatalf("close admission: %v", err)
		}
	}
	if err := h.loop.markProviderTerminalHandoffPending(context.Background(), job); err != nil {
		t.Fatalf("mark handoff pending: %v", err)
	}
	return invocation
}

func TestLostHandoffOfARequestWithoutProviderAnswerIsSettledByAbandonment(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.lostHandoffCandidate(t, 1, "")

	if err := h.loop.settleLostProviderTerminalHandoffs(context.Background(), false); err != nil {
		t.Fatalf("settle lost handoff: %v", err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeFailed || settlement.FailureReasonCode != "provider_terminal_handoff_lost" {
		t.Fatalf("lost handoff was not settled as a failure: found=%t settlement=%#v err=%v", found, settlement, err)
	}
	if executions := h.requests.executions(invocation.ProviderInvocationID); executions != 0 {
		t.Fatalf("recovery redispatched the provider request %d times", executions)
	}
}

func TestLostHandoffOfACompletedAnswerIsSettledAsLostBecauseNothingRecordedIt(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.lostHandoffCandidate(t, 1, "Builder complete.")

	if err := h.loop.settleLostProviderTerminalHandoffs(context.Background(), false); err != nil {
		t.Fatalf("settle lost handoff: %v", err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeFailed || settlement.FailureReasonCode != "provider_terminal_handoff_lost" {
		t.Fatalf("a completed answer whose handoff never became durable must settle as lost: found=%t settlement=%#v err=%v", found, settlement, err)
	}
}

func TestOrphanedRequestWithAnUnreceiptedWriteStaysBlockedWithoutStoppingOtherRecoveries(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	blocked := h.addInvocation(t, 1)
	binding := h.requests.issueDispatch(t, blocked.ProviderInvocationID)
	if _, err := h.requests.authority.AdmitTool(context.Background(), providerrequest.ToolCall{
		Identity: binding.Identity, MessageID: "msg_fixture_write", CallID: "call_fixture_write", Tool: "write", Input: []byte(`{"path":"a.txt"}`),
	}); err != nil {
		t.Fatal(err)
	}
	attemptcancel.Queue(t, h.db, attemptcancel.Request{ID: "cancel_blocked", AttemptID: blocked.AttemptID, ReasonCode: "run_terminalized", At: terminalHandoffFixtureNow})
	recoverable := h.lostHandoffCandidate(t, 2, "")

	if err := h.loop.settleLostProviderTerminalHandoffs(context.Background(), false); err != nil {
		t.Fatalf("a blocked request must not abort recovery: %v", err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), blocked.ProviderInvocationID); err != nil || found {
		t.Fatalf("a request with an unreceipted write was settled: found=%t err=%v", found, err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), recoverable.ProviderInvocationID); err != nil || !found {
		t.Fatalf("an unrelated lost handoff was not recovered: found=%t err=%v", found, err)
	}
	// The operator is told why, once, however often recovery looks again.
	if err := h.loop.settleLostProviderTerminalHandoffs(context.Background(), false); err != nil {
		t.Fatalf("second recovery pass: %v", err)
	}
	if count := countTestRows(t, h.db, `SELECT COUNT(1) FROM events WHERE attempt_id = ? AND event_type = 'attempt.recovery_blocked'`, blocked.AttemptID); count != 1 {
		t.Fatalf("recovery_blocked events=%d, want exactly 1", count)
	}
}

func TestCancelledAttemptWhoseWorkerIsGoneIsSettledCancelledAfterRestart(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	attemptcancel.Queue(t, h.db, attemptcancel.Request{ID: "cancel_orphan", AttemptID: invocation.AttemptID, ReasonCode: "run_terminalized", At: terminalHandoffFixtureNow})
	if quiescent, err := h.store.AttemptCommandGuardiansQuiescent(context.Background(), invocation.AttemptID); err != nil || quiescent {
		t.Fatalf("a request nobody settled must not be quiescent: %t %v", quiescent, err)
	}

	if err := h.loop.settleLostProviderTerminalHandoffs(context.Background(), false); err != nil {
		t.Fatalf("settle orphaned cancellation: %v", err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
	if err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeCancelled {
		t.Fatalf("orphaned cancellation was not settled as cancelled: found=%t settlement=%#v err=%v", found, settlement, err)
	}
	if quiescent, err := h.store.AttemptCommandGuardiansQuiescent(context.Background(), invocation.AttemptID); err != nil || !quiescent {
		t.Fatalf("a settled cancellation must release the attempt: %t %v", quiescent, err)
	}
}

func TestStoppedServerReleasesItsOrphanedAttemptAtStartup(t *testing.T) {
	for _, tc := range []struct {
		name    string
		stopped bool
	}{{"server proven stopped", true}, {"server still running", false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			h := newTerminalHandoffHarness(t)
			invocation := h.addInvocation(t, 1)
			binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
			if _, err := h.requests.authority.AdmitTool(context.Background(), providerrequest.ToolCall{
				Identity: binding.Identity, MessageID: "msg_fixture_write", CallID: "call_fixture_write", Tool: "write", Input: []byte(`{"path":"a.txt"}`),
			}); err != nil {
				t.Fatal(err)
			}
			h.requests.claimCommand(t, invocation.ProviderInvocationID)
			if err := h.requests.authority.RegisterServerInstance(context.Background(), providerrequest.ServerInstance{ID: binding.Identity.InstanceID, GuardID: "guard-server", OwnershipJSON: `{"ChildPID":1,"TreeID":1}`}); err != nil {
				t.Fatal(err)
			}
			attemptcancel.Queue(t, h.db, attemptcancel.Request{ID: "cancel_server", AttemptID: invocation.AttemptID, ReasonCode: "run_terminalized", At: terminalHandoffFixtureNow})
			h.loop.guardianRuntimeRoot = h.runtimeDir
			h.loop.serverAbsent = func(int, int, string, string) bool { return tc.stopped }

			unproven, err := h.loop.recoverServerInstances(context.Background())
			if err != nil || (len(unproven) == 1) == tc.stopped {
				t.Fatalf("recover server instances: unproven=%v err=%v", unproven, err)
			}
			if err := h.loop.settleLostProviderTerminalHandoffs(context.Background(), false); err != nil {
				t.Fatalf("settle orphaned attempt: %v", err)
			}
			settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(context.Background(), invocation.ProviderInvocationID)
			if err != nil {
				t.Fatal(err)
			}
			if found != tc.stopped {
				t.Fatalf("settled=%t with the server stopped=%t: %#v", found, tc.stopped, settlement)
			}
			if tc.stopped && settlement.Outcome != executionstore.ProviderCompletionOutcomeCancelled {
				t.Fatalf("the orphaned cancellation must settle as cancelled: %#v", settlement)
			}
		})
	}
}

// serverEvidenceFixture is an attempt orphaned with an unreceipted write by a
// server that is registered but not yet proven stopped.
func (h terminalHandoffHarness) serverEvidenceFixture(t *testing.T) (executionstore.ProviderInvocation, providerrequest.ServerInstance) {
	t.Helper()
	invocation := h.addInvocation(t, 1)
	binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	if _, err := h.requests.authority.AdmitTool(context.Background(), providerrequest.ToolCall{
		Identity: binding.Identity, MessageID: "msg_fixture_write", CallID: "call_fixture_write", Tool: "write", Input: []byte(`{"path":"a.txt"}`),
	}); err != nil {
		t.Fatal(err)
	}
	instance := providerrequest.ServerInstance{ID: binding.Identity.InstanceID, GuardID: "guard-server", OwnershipJSON: `{"ChildPID":1,"TreeID":1}`}
	if err := h.requests.authority.RegisterServerInstance(context.Background(), instance); err != nil {
		t.Fatal(err)
	}
	attemptcancel.Queue(t, h.db, attemptcancel.Request{ID: "cancel_server", AttemptID: invocation.AttemptID, ReasonCode: "run_terminalized", At: terminalHandoffFixtureNow})
	h.loop.guardianRuntimeRoot = h.runtimeDir
	h.loop.serverAbsent = func(int, int, string, string) bool { return false }
	return invocation, instance
}

func TestServerStillBeingTornDownIsProvenOnALaterPass(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation, instance := h.serverEvidenceFixture(t)
	ctx := context.Background()
	if unproven, err := h.loop.recoverServerInstances(ctx); err != nil || len(unproven) != 1 {
		t.Fatalf("a server that is not yet gone must stay unproven: %v %v", unproven, err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID); err != nil || found {
		t.Fatalf("an attempt of an unproven server was settled: found=%t err=%v", found, err)
	}
	// The guardian publishes its stop evidence after the first pass.
	evidence := processguardian.Result{Ownership: processguardian.Ownership{GuardID: instance.GuardID}, Quiescent: true}
	writeServerStopEvidence(t, h.runtimeDir, evidence)
	if unproven, err := h.loop.recoverServerInstances(ctx); err != nil || len(unproven) != 0 {
		t.Fatalf("the later pass must prove the server from its evidence: %v %v", unproven, err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatal(err)
	}
	if settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID); err != nil || !found || settlement.Outcome != executionstore.ProviderCompletionOutcomeCancelled {
		t.Fatalf("a proven server must release its attempt: found=%t settlement=%#v err=%v", found, settlement, err)
	}
	var basis string
	if err := h.db.QueryRow(`SELECT quiescence_basis FROM provider_server_instances WHERE instance_id=?`, instance.ID).Scan(&basis); err != nil || basis != string(providerrequest.ClosedByGuardian) {
		t.Fatalf("closure basis %q %v", basis, err)
	}
	if _, err := os.Stat(filepath.Join(h.runtimeDir, "provider-process-guards", "quiescence")); err == nil {
		entries, _ := os.ReadDir(filepath.Join(h.runtimeDir, "provider-process-guards", "quiescence"))
		if len(entries) != 0 {
			t.Fatalf("the evidence that proved the stop must be removed once recorded: %d files", len(entries))
		}
	}
}

// writeServerStopEvidence writes a guardian's durable record where recovery
// reads it: a file named by the hash of the guard ID.
func writeServerStopEvidence(t *testing.T, runtimeRoot string, result processguardian.Result) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "result", "result": result})
	if err != nil {
		t.Fatal(err)
	}
	directory := filepath.Join(runtimeRoot, "provider-process-guards", "quiescence")
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	name := sha256.Sum256([]byte(result.GuardID))
	if err := os.WriteFile(filepath.Join(directory, fmt.Sprintf("%x.json", name[:])), raw, 0o600); err != nil {
		t.Fatal(err)
	}
}

// interruptedByStoppedProcess leaves attempt 1 running as a stopped process
// would, restarts Kingdom's recovery over it and returns the attempt.
func interruptedByStoppedProcess(t *testing.T, h terminalHandoffHarness, partialFilesKept bool) executionstore.ProviderInvocation {
	t.Helper()
	ctx := context.Background()
	invocation := h.addInvocation(t, 1)
	h.runningHandoffJob(t, invocation, 1)
	binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	if err := h.requests.authority.CloseAdmission(ctx, binding.Identity); err != nil {
		t.Fatal(err)
	}
	h.loop.provider = checkpointTestProvider{Provider: h.loop.provider, capture: func(context.Context, providerexecution.RequestIdentity) (opencode.SessionCheckpoint, error) {
		return opencode.SessionCheckpoint{MessageID: "msg_before_stop", MessagesSHA256: strings.Repeat("a", 64)}, nil
	}}
	if partialFilesKept {
		target, err := h.fsStore.GetExecutionTarget(ctx, invocation.RunID)
		if err != nil {
			t.Fatal(err)
		}
		if err := h.fsStore.UpdateExecutionTargetState(ctx, invocation.RunID, "attempt_dirty", target.TrustedSnapshotID, invocation.AttemptID, terminalHandoffFixtureNow); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := h.store.ExpireProviderExecutionLeases(ctx, "2026-03-01T12:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatal(err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID)
	if err != nil || !found || settlement.FailureReasonCode != state.ReasonCodeRuntimeInterrupted {
		t.Fatalf("settlement found=%t %#v err=%v", found, settlement, err)
	}
	if _, err := h.loop.drainExecutionOutbox(ctx); err != nil {
		t.Fatal(err)
	}
	if executions := h.requests.executions(invocation.ProviderInvocationID); executions != 0 {
		t.Fatalf("recovery repeated the interrupted request %d times", executions)
	}
	return invocation
}

// A process that stopped mid-step leaves its attempt running. Startup records
// that its process stopped, so recovery settles it as interrupted and Kingdom
// continues the builder from its checkpoint instead of failing the run.
func TestStartupContinuesABuilderStepItsStoppedProcessLeftRunning(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := interruptedByStoppedProcess(t, h, true)
	var trigger, status, runStatus string
	if err := h.db.QueryRow(`SELECT r.trigger, nr.node_status, wr.run_status FROM node_attempt_recoveries r
		JOIN node_runs nr ON nr.node_run_id = r.target_node_run_id JOIN workflow_runs wr ON wr.run_id = r.run_id
		WHERE r.source_attempt_id = ?`, invocation.AttemptID).Scan(&trigger, &status, &runStatus); err != nil {
		t.Fatalf("no continuation was queued: %v", err)
	}
	if trigger != state.RecoveryTriggerRestartResume || status != "ready" || runStatus != "running" {
		t.Fatalf("continuation trigger=%s status=%s run=%s", trigger, status, runStatus)
	}
}

// Without its partial files a builder cannot resume. One that had not written
// or run anything yet changed nothing, so it starts again from the trusted base.
func TestStartupStartsAgainABuilderStepThatChangedNothingYet(t *testing.T) {
	t.Parallel()
	h := newTerminalHandoffHarness(t)
	invocation := interruptedByStoppedProcess(t, h, false)
	var trigger, status string
	if err := h.db.QueryRow(`SELECT r.trigger, nr.node_status FROM node_attempt_recoveries r JOIN node_runs nr ON nr.node_run_id = r.target_node_run_id
		WHERE r.source_attempt_id = ?`, invocation.AttemptID).Scan(&trigger, &status); err != nil {
		t.Fatalf("no continuation was queued: %v", err)
	}
	if trigger != state.RecoveryTriggerRestartRerun || status != "ready" {
		t.Fatalf("continuation trigger=%s status=%s", trigger, status)
	}
}

// A worker that is alive but cannot save the provider's answer marks its own
// recovery. That is not a stop of Kingdom, so the step is not continued.
func TestLostHandoffOfALiveWorkerIsNotTakenForAStop(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	job := h.runningHandoffJob(t, invocation, 1)
	binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	if err := h.requests.authority.CloseAdmission(ctx, binding.Identity); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.markProviderTerminalRecoveryRequired(ctx, job); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.ExpireProviderExecutionLeases(ctx, "2026-03-01T12:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatal(err)
	}
	settlement, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID)
	if err != nil || !found || settlement.FailureReasonCode != "provider_terminal_handoff_lost" {
		t.Fatalf("settlement found=%t %#v err=%v", found, settlement, err)
	}
}

// A step a stopped process left with a write it never confirmed may still
// change the project, so it is neither continued nor taken by the stale or
// timeout recovery. It stays visibly blocked until its request closes.
func TestStartupLeavesAStoppedStepWithAnUnconfirmedWriteVisiblyBlocked(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	h := newTerminalHandoffHarness(t)
	invocation := h.addInvocation(t, 1)
	h.runningHandoffJob(t, invocation, 1)
	binding := h.requests.issueDispatch(t, invocation.ProviderInvocationID)
	if _, err := h.requests.authority.AdmitTool(ctx, providerrequest.ToolCall{
		Identity: binding.Identity, MessageID: "msg_fixture_write", CallID: "call_fixture_write", Tool: "write", Input: []byte(`{"path":"a.txt"}`),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.store.ExpireProviderExecutionLeases(ctx, "2026-03-01T12:00:00Z"); err != nil {
		t.Fatal(err)
	}
	if err := h.loop.settleLostProviderTerminalHandoffs(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, found, err := h.store.GetProviderCompletionSettlementByInvocation(ctx, invocation.ProviderInvocationID); err != nil || found {
		t.Fatalf("a step with an unconfirmed write was settled: found=%t err=%v", found, err)
	}
	if blocked := countTestRows(t, h.db, `SELECT COUNT(*) FROM events WHERE attempt_id = '`+invocation.AttemptID+`' AND event_type = '`+recoveryBlockedEventType+`'`); blocked != 1 {
		t.Fatalf("the blocked step is not visible: %d blocked events", blocked)
	}
	var state string
	if err := h.db.QueryRow(`SELECT state FROM attempt_executions WHERE attempt_id = ?`, invocation.AttemptID).Scan(&state); err != nil || state != "running" {
		t.Fatalf("attempt state=%s err=%v", state, err)
	}
}
