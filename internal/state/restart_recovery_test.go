package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

// interruptedAttemptFixture is run_1's work_intake attempt after Kingdom's stop
// interrupted it, with a usable checkpoint. builder makes it a step whose files
// Kingdom publishes.
func interruptedAttemptFixture(t *testing.T, builder bool) (*sql.DB, InterruptedAttemptRecoveryRequest) {
	t.Helper()
	return interruptedAttemptFixtureWith(t, builder, builder)
}

// interruptedAttemptFixtureWith pins the run's agent configuration, which a
// resume needs, only when pinned is set.
func interruptedAttemptFixtureWith(t *testing.T, builder, pinned bool) (*sql.DB, InterruptedAttemptRecoveryRequest) {
	t.Helper()
	db, capture := resumeCheckpointFixture(t)
	if _, err := PersistAttemptResumeCheckpoint(context.Background(), db, capture); err != nil {
		t.Fatal(err)
	}
	mustExec(t, db, `UPDATE attempt_executions SET failure_code='runtime_interrupted' WHERE attempt_id='`+capture.SourceAttemptID+`'`)
	if builder {
		mustExec(t, db, `UPDATE workflow_nodes SET node_class='delegated_execution' WHERE node_id='work_intake'`)
	}
	if pinned {
		pinResumeRunConfiguration(t, db)
	}
	transition := baseTransitionRequest(EntityTypeNode, "running", "failed")
	transition.NodeRunID = sql.NullString{String: "nr_1", Valid: true}
	transition.AttemptID = capture.SourceAttemptID
	transition.ReasonCode = ReasonCodeRuntimeInterrupted
	transition.EventType = "attempt.failed"
	transition.OccurredAt = capture.CapturedAt
	seq := 0
	return db, InterruptedAttemptRecoveryRequest{Transition: transition, GenerateID: func(prefix string) string { seq++; return fmt.Sprintf("%s_restart_%d", prefix, seq) }}
}

func restartRecoveryRow(t *testing.T, db *sql.DB, targetNodeRunID string) (trigger, source, checkpoint string) {
	t.Helper()
	var pinned sql.NullString
	if err := db.QueryRow(`SELECT trigger, source_attempt_id, checkpoint_source_attempt_id FROM node_attempt_recoveries WHERE target_node_run_id=?`, targetNodeRunID).Scan(&trigger, &source, &pinned); err != nil {
		t.Fatalf("recovery row for %s: %v", targetNodeRunID, err)
	}
	return trigger, source, pinned.String
}

func TestKingdomResumesABuilderStepItsStopInterrupted(t *testing.T) {
	db, req := interruptedAttemptFixture(t, true)
	queued, scheduled, err := NewTransitionService(db, nil).RecordInterruptedAttemptRecovery(context.Background(), req)
	if err != nil || !scheduled || queued.Attempt != 2 {
		t.Fatalf("queued=%+v scheduled=%t err=%v", queued, scheduled, err)
	}
	if trigger, source, checkpoint := restartRecoveryRow(t, db, queued.NodeRunID); trigger != RecoveryTriggerRestartResume || source != req.Transition.AttemptID || checkpoint != req.Transition.AttemptID {
		t.Fatalf("recovery=%s source=%s checkpoint=%s", trigger, source, checkpoint)
	}
	input, err := LoadAttemptResumeInput(context.Background(), db, queued.NodeRunID)
	if err != nil || input.Checkpoint.SourceAttemptID != req.Transition.AttemptID {
		t.Fatalf("the continuation does not resume the checkpoint: %+v %v", input.Checkpoint, err)
	}
	if got := queryNodeStatus(t, db, "nr_1"); got != "failed" {
		t.Fatalf("interrupted step status=%s", got)
	}
	if got := queryNodeStatus(t, db, queued.NodeRunID); got != "ready" {
		t.Fatalf("continuation status=%s", got)
	}
	if got := queryRunStatus(t, db, "run_1"); got != "running" {
		t.Fatalf("run status=%s", got)
	}
	var events int
	if err := db.QueryRow(`SELECT count(*) FROM events WHERE event_type='attempt.resume_queued' AND reason_code='runtime_interrupted' AND json_extract(payload_json,'$.recovery_trigger')='restart_resume'`).Scan(&events); err != nil || events != 1 {
		t.Fatalf("resume events=%d err=%v", events, err)
	}
}

func TestKingdomStartsAgainAnInterruptedStepWhoseFilesItDoesNotPublish(t *testing.T) {
	db, req := interruptedAttemptFixture(t, false)
	queued, scheduled, err := NewTransitionService(db, nil).RecordInterruptedAttemptRecovery(context.Background(), req)
	if err != nil || !scheduled {
		t.Fatalf("scheduled=%t err=%v", scheduled, err)
	}
	if trigger, source, checkpoint := restartRecoveryRow(t, db, queued.NodeRunID); trigger != RecoveryTriggerRestartRerun || source != req.Transition.AttemptID || checkpoint != "" {
		t.Fatalf("recovery=%s source=%s checkpoint=%s", trigger, source, checkpoint)
	}
	if _, err := LoadAttemptResumeInput(context.Background(), db, queued.NodeRunID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("a fresh start adopted a conversation: %v", err)
	}
	if got := queryNodeStatus(t, db, queued.NodeRunID); got != "ready" {
		t.Fatalf("continuation status=%s", got)
	}
}

// A continuation that is interrupted again is left to the operator, so a step
// that stops Kingdom cannot loop.
func TestKingdomContinuesAnInterruptedStepOnlyOnceInARow(t *testing.T) {
	db, req := interruptedAttemptFixture(t, false)
	service := NewTransitionService(db, nil)
	queued, scheduled, err := service.RecordInterruptedAttemptRecovery(context.Background(), req)
	if err != nil || !scheduled {
		t.Fatalf("first interruption: scheduled=%t err=%v", scheduled, err)
	}
	again := fmt.Sprintf("run_1:work_intake:%d", queued.Attempt)
	mustExec(t, db, `INSERT INTO attempt_executions (attempt_id, run_id, node_run_id, state, failure_code, completion_mode, created_at, updated_at) VALUES ('`+again+`', 'run_1', '`+queued.NodeRunID+`', 'committed_failure', 'runtime_interrupted', 'server_response', '2026-03-01T12:40:00Z', '2026-03-01T12:40:00Z')`)
	mustExec(t, db, `UPDATE node_runs SET node_status='running' WHERE node_run_id='`+queued.NodeRunID+`'`)
	second := req
	second.Transition.TransitionID, second.Transition.EventID = "tr_again", "evt_again"
	second.Transition.NodeRunID = sql.NullString{String: queued.NodeRunID, Valid: true}
	second.Transition.AttemptID = again
	if _, scheduled, err := service.RecordInterruptedAttemptRecovery(context.Background(), second); err != nil || scheduled {
		t.Fatalf("second interruption in a row was continued: scheduled=%t err=%v", scheduled, err)
	}
	if got := queryNodeStatus(t, db, queued.NodeRunID); got != "running" {
		t.Fatalf("a refused recovery changed the step: %s", got)
	}
}

// A builder that cannot resume may still start again from its trusted base
// when the interrupted attempt changed nothing; once it wrote or ran anything,
// starting again could repeat that, so the operator decides.
func TestKingdomStartsAgainABuilderThatCannotResumeOnlyIfItChangedNothing(t *testing.T) {
	for _, changed := range []bool{false, true} {
		t.Run(fmt.Sprintf("changed=%t", changed), func(t *testing.T) {
			db, req := interruptedAttemptFixture(t, true)
			mustExec(t, db, `DROP TRIGGER attempt_resume_checkpoints_retained`)
			mustExec(t, db, `DELETE FROM attempt_resume_checkpoints`)
			if changed {
				mustExec(t, db, `INSERT INTO provider_tool_grants(grant_id,binding_id,message_id,call_id,tool,input_json,identity_digest,changes_workspace,outcome,native_started,completed_at,created_at) SELECT 'grant',binding_id,'message','call','write','{}','`+strings.Repeat("c", 64)+`',1,'completed',1,created_at,created_at FROM provider_requests`)
			}
			queued, scheduled, err := NewTransitionService(db, nil).RecordInterruptedAttemptRecovery(context.Background(), req)
			if err != nil || scheduled == changed {
				t.Fatalf("scheduled=%t err=%v", scheduled, err)
			}
			if !changed {
				if trigger, _, checkpoint := restartRecoveryRow(t, db, queued.NodeRunID); trigger != RecoveryTriggerRestartRerun || checkpoint != "" {
					t.Fatalf("recovery=%s checkpoint=%s", trigger, checkpoint)
				}
			}
		})
	}
}

func TestKingdomLeavesAnInterruptedStepAloneWhenItCannotContinueIt(t *testing.T) {
	for _, scenario := range []string{"unusable_checkpoint", "other_failure", "run_not_running", "not_latest", "already_projected", "pending_completion"} {
		t.Run(scenario, func(t *testing.T) {
			db, req := interruptedAttemptFixture(t, true)
			switch scenario {
			case "unusable_checkpoint":
				mustExec(t, db, `INSERT INTO provider_command_calls(claim_id,binding_id,message_id,call_id,tool,input_json,identity_digest,command_ordinal,created_at) SELECT 'claim',binding_id,'message','call','shell','{}','`+strings.Repeat("b", 64)+`',1,created_at FROM provider_requests`)
			case "other_failure":
				mustExec(t, db, `UPDATE attempt_executions SET failure_code='provider_unknown_failure'`)
			case "run_not_running":
				mustExec(t, db, `UPDATE workflow_runs SET run_status='cancelled'`)
			case "not_latest":
				mustExec(t, db, `INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version) VALUES ('nr_later', 'run_1', 'work_intake', 5, 1, 'pending', 'governance', 'agent_governance', 1)`)
			case "already_projected":
				req.RequireUnprojected = true
				mustExec(t, db, `UPDATE node_runs SET node_status='failed' WHERE node_run_id='nr_1'`)
			case "pending_completion":
				req.RequireUnprojected = true
				mustExec(t, db, `INSERT INTO attempt_outbox(outbox_id,attempt_id,run_id,node_run_id,terminal_seq,terminal_state,payload_json,status,created_at,updated_at) SELECT 'outbox',attempt_id,run_id,node_run_id,1,state,'{}','pending',created_at,created_at FROM attempt_executions`)
			}
			before := queryNodeStatus(t, db, "nr_1")
			if _, scheduled, err := NewTransitionService(db, nil).RecordInterruptedAttemptRecovery(context.Background(), req); err != nil || scheduled {
				t.Fatalf("scheduled=%t err=%v", scheduled, err)
			}
			if got := queryNodeStatus(t, db, "nr_1"); got != before {
				t.Fatalf("a refused recovery changed the step: %s -> %s", before, got)
			}
			var restarts int
			if err := db.QueryRow(`SELECT count(*) FROM node_attempt_recoveries WHERE trigger IN ('restart_resume','restart_rerun')`).Scan(&restarts); err != nil || restarts != 0 {
				t.Fatalf("restart recoveries=%d err=%v", restarts, err)
			}
		})
	}
}

func TestRecoveryProvenancePinsACheckpointOnlyForAResume(t *testing.T) {
	db, req := interruptedAttemptFixture(t, true)
	attempt := 1
	insert := func(target, trigger, checkpoint string) error {
		attempt++
		mustExec(t, db, fmt.Sprintf(`INSERT INTO node_runs (node_run_id, run_id, node_id, attempt, wave, node_status, required_role, agent_id, row_version) VALUES ('%s', 'run_1', 'work_intake', %d, 1, 'pending', 'governance', 'agent_governance', 1)`, target, attempt))
		_, err := db.Exec(`INSERT INTO node_attempt_recoveries (target_node_run_id, run_id, node_id, source_attempt_id, source_node_run_id, trigger, reason_code, scheduled_at, checkpoint_source_attempt_id) VALUES (?, 'run_1', 'work_intake', ?, 'nr_1', ?, 'runtime_interrupted', '2026-03-01T12:00:00Z', NULLIF(?, ''))`, target, req.Transition.AttemptID, trigger, checkpoint)
		return err
	}
	if err := insert("nr_a", RecoveryTriggerRestartResume, ""); err == nil {
		t.Fatal("a restart resume without a checkpoint was accepted")
	}
	if err := insert("nr_b", RecoveryTriggerRestartRerun, req.Transition.AttemptID); err == nil {
		t.Fatal("a restart rerun pinned a checkpoint")
	}
	if err := insert("nr_c", RecoveryTriggerRestartResume, req.Transition.AttemptID); err != nil {
		t.Fatalf("a restart resume pinned to its checkpoint was refused: %v", err)
	}
}

// A crash after the interrupted attempt was recorded but before its step was
// projected leaves the repair to the reconciler, which applies the same rule
// and never asks the retry policy about Kingdom's own stop.
func TestReconcilerContinuesAnUnprojectedInterruptedStep(t *testing.T) {
	for _, continues := range []bool{true, false} {
		t.Run(fmt.Sprintf("continues=%t", continues), func(t *testing.T) {
			db, _ := interruptedAttemptFixture(t, true)
			if !continues {
				mustExec(t, db, `INSERT INTO provider_command_calls(claim_id,binding_id,message_id,call_id,tool,input_json,identity_digest,command_ordinal,created_at) SELECT 'claim',binding_id,'message','call','shell','{}','`+strings.Repeat("b", 64)+`',1,created_at FROM provider_requests`)
			}
			r := NewReconciler(db, nil, alwaysRetryPlanner{}, nil)
			ctx := context.Background()
			now := time.Date(2026, 3, 1, 12, 45, 0, 0, time.UTC)
			if err := r.recoverUnprojectedAutomaticWorkOrderRetries(ctx, now); err != nil {
				t.Fatal(err)
			}
			if err := r.projectDurableTerminalNodes(ctx, now); err != nil {
				t.Fatal(err)
			}
			var decisions, restarts int
			if err := db.QueryRow(`SELECT (SELECT count(*) FROM retry_decisions), (SELECT count(*) FROM node_attempt_recoveries WHERE trigger = 'restart_resume')`).Scan(&decisions, &restarts); err != nil {
				t.Fatal(err)
			}
			if decisions != 0 {
				t.Fatalf("the retry policy decided about Kingdom's own stop: %d decisions", decisions)
			}
			want := 0
			if continues {
				want = 1
			}
			if restarts != want {
				t.Fatalf("restart continuations=%d, want %d", restarts, want)
			}
			if got := queryNodeStatus(t, db, "nr_1"); got != "failed" {
				t.Fatalf("interrupted step status=%s", got)
			}
		})
	}
}

// Completion and the reconciler can both reach an interrupted attempt; whichever
// projects it first queues the continuation, and the other changes nothing.
func TestInterruptedAttemptIsContinuedOnceWhenCompletionAndReconcilerRace(t *testing.T) {
	for _, reconcilerFirst := range []bool{false, true} {
		t.Run(fmt.Sprintf("reconcilerFirst=%t", reconcilerFirst), func(t *testing.T) {
			db, completion := interruptedAttemptFixture(t, false)
			reconciler := completion
			reconciler.RequireUnprojected = true
			reconciler.Transition.TransitionID, reconciler.Transition.EventID = "tr_reconcile", "evt_reconcile"
			first, second := completion, reconciler
			if reconcilerFirst {
				first, second = reconciler, completion
			}
			service := NewTransitionService(db, nil)
			if _, scheduled, err := service.RecordInterruptedAttemptRecovery(context.Background(), first); err != nil || !scheduled {
				t.Fatalf("first: scheduled=%t err=%v", scheduled, err)
			}
			_, scheduled, err := service.RecordInterruptedAttemptRecovery(context.Background(), second)
			var conflict *StateConflictError
			if scheduled || (err != nil && !errors.As(err, &conflict)) {
				t.Fatalf("second: scheduled=%t err=%v", scheduled, err)
			}
			var continuations int
			if err := db.QueryRow(`SELECT count(*) FROM node_attempt_recoveries`).Scan(&continuations); err != nil || continuations != 1 {
				t.Fatalf("continuations=%d err=%v", continuations, err)
			}
		})
	}
}

// Only a checkpoint the loader refused makes a step not resumable; a failure to
// read it, such as a busy database, must reach the caller and be retried.
func TestOnlyARefusedCheckpointCountsAsUnusable(t *testing.T) {
	if !isResumeSourceUnusable(resumeSourceUnusable(errors.New("resume checkpoint is incomplete"))) {
		t.Fatal("a refused checkpoint was not unusable")
	}
	if !isResumeSourceUnusable(fmt.Errorf("load: %w", sql.ErrNoRows)) {
		t.Fatal("a missing checkpoint was not unusable")
	}
	if isResumeSourceUnusable(errors.New("database is locked (5)")) {
		t.Fatal("a read failure was taken for an unusable checkpoint")
	}
}

// A run whose pinned configuration cannot continue a conversation cannot resume
// its builder even with a usable checkpoint, exactly as for an operator's Resume.
func TestKingdomDoesNotResumeABuilderItsRunCannotResume(t *testing.T) {
	db, req := interruptedAttemptFixtureWith(t, true, false)
	queued, scheduled, err := NewTransitionService(db, nil).RecordInterruptedAttemptRecovery(context.Background(), req)
	if err != nil || !scheduled {
		t.Fatalf("scheduled=%t err=%v", scheduled, err)
	}
	if trigger, _, checkpoint := restartRecoveryRow(t, db, queued.NodeRunID); trigger != RecoveryTriggerRestartRerun || checkpoint != "" {
		t.Fatalf("an unresumable run was resumed: recovery=%s checkpoint=%s", trigger, checkpoint)
	}
}
