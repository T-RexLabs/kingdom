package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"kingdom/internal/core/workflow"
	"kingdom/internal/sqlitex"
)

// ReasonCodeRuntimeInterrupted marks an attempt that ended because the Kingdom
// process running it stopped, not because of anything the step did.
const ReasonCodeRuntimeInterrupted = "runtime_interrupted"

// RuntimeInterruptedFailureText is the operator-facing reason of such an attempt.
const RuntimeInterruptedFailureText = "Kingdom stopped while this step was running."

const (
	RecoveryTriggerRestartResume = "restart_resume"
	RecoveryTriggerRestartRerun  = "restart_rerun"
)

// InterruptedAttemptRecoveryRequest carries the failed-node transition of an
// attempt that Kingdom's own stop interrupted.
type InterruptedAttemptRecoveryRequest struct {
	Transition TransitionRequest
	// RequireUnprojected limits the recovery to an attempt that no completion
	// has projected yet, for the reconciler's repair pass.
	RequireUnprojected bool
	GenerateID         func(string) string
}

// RecordInterruptedAttemptRecovery fails the interrupted attempt's step and, in
// the same transaction, queues the attempt that continues it:
//   - a step whose files Kingdom publishes resumes from its checkpoint, so no
//     change it made is repeated, or starts again if it changed nothing yet;
//   - any other step changes nothing Kingdom keeps, so it starts again.
//
// Kingdom continues a step only once in a row: an attempt that was itself a
// restart continuation is not continued again. When the step cannot continue,
// nothing is written and false is returned; the caller then fails the step as
// usual and the run offers Resume and Rerun.
func (s *TransitionService) RecordInterruptedAttemptRecovery(ctx context.Context, req InterruptedAttemptRecoveryRequest) (QueuedNodeAttempt, bool, error) {
	transition := req.Transition
	if transition.Entity != EntityTypeNode || transition.ToState != "failed" || !transition.NodeRunID.Valid || strings.TrimSpace(transition.AttemptID) == "" {
		return QueuedNodeAttempt{}, false, fmt.Errorf("interrupted attempt recovery requires a failed node transition")
	}
	var queued QueuedNodeAttempt
	var scheduled bool
	_, err := sqlitex.Retry(ctx, func() error {
		queued, scheduled = QueuedNodeAttempt{}, false
		tx, err := s.db.BeginTx(ctx, nil)
		if err != nil {
			return fmt.Errorf("begin interrupted attempt recovery: %w", err)
		}
		committed := false
		defer func() {
			if !committed {
				_ = tx.Rollback()
			}
		}()
		plan, eligible, err := planInterruptedAttemptRecoveryTx(ctx, tx, req)
		if err != nil || !eligible {
			return err
		}
		applied := transition
		if req.RequireUnprojected {
			applied.FromState = plan.nodeStatus
		}
		if err := s.applyTx(ctx, tx, applied); err != nil {
			return err
		}
		if err := resolveFailedWorkOrderRetryTx(ctx, tx, applied); err != nil {
			return err
		}
		queued, err = s.insertPendingNodeAttemptWithAgentTx(ctx, tx, applied.RunID, plan.nodeID, plan.requiredRole, plan.agentID, plan.wave, applied.OccurredAt, req.GenerateID)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO node_attempt_recoveries
			(target_node_run_id, run_id, node_id, source_attempt_id, source_node_run_id, trigger, reason_code, scheduled_at, checkpoint_source_attempt_id)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, NULLIF(?, ''))`,
			queued.NodeRunID, applied.RunID, plan.nodeID, plan.sourceAttemptID, plan.sourceNodeRunID, plan.trigger, ReasonCodeRuntimeInterrupted, applied.OccurredAt, plan.checkpointSourceID); err != nil {
			return fmt.Errorf("persist restart recovery provenance: %w", err)
		}
		targetAttemptID := composeAttemptID(applied.RunID, plan.nodeID, queued.Attempt)
		payload, err := marshalRetryRecoveryEventPayload(retryRecoveryEventPayload{
			NodeID:          plan.nodeID,
			NodeRunID:       queued.NodeRunID,
			RecoveryTrigger: plan.trigger,
			RecoveryPhase:   "scheduled",
			ErrorCode:       ReasonCodeRuntimeInterrupted,
			SourceAttemptID: plan.sourceAttemptID,
			SourceNodeRunID: plan.sourceNodeRunID,
			TargetAttemptID: targetAttemptID,
			TargetNodeRunID: queued.NodeRunID,
			ScheduledAt:     applied.OccurredAt,
		})
		if err != nil {
			return fmt.Errorf("marshal restart recovery event: %w", err)
		}
		eventType, reasonText := "attempt.rerun_queued", "Kingdom stopped while this step was running, so it starts the step again."
		if plan.trigger == RecoveryTriggerRestartResume {
			eventType, reasonText = "attempt.resume_queued", "Kingdom stopped while this step was running, so it resumes the step from where it stopped."
		}
		if err := s.applyTx(ctx, tx, TransitionRequest{
			TransitionID:    "tr_restart_" + queued.NodeRunID + "_ready",
			EventID:         "evt_restart_" + queued.NodeRunID + "_ready",
			RunID:           applied.RunID,
			NodeRunID:       sql.NullString{String: queued.NodeRunID, Valid: true},
			Entity:          EntityTypeNode,
			FromState:       "pending",
			ToState:         "ready",
			ActorID:         applied.ActorID,
			RoleID:          applied.RoleID,
			AuthoritySource: applied.AuthoritySource,
			ReasonCode:      ReasonCodeRuntimeInterrupted,
			ReasonText:      reasonText,
			CorrelationID:   applied.CorrelationID,
			CausationID:     "caus_restart_" + applied.AttemptID,
			OccurredAt:      applied.OccurredAt,
			AttemptID:       targetAttemptID,
			SchemaVersion:   "v1",
			EventType:       eventType,
			EventSeq:        1,
			PayloadJSON:     payload,
		}); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return fmt.Errorf("commit interrupted attempt recovery: %w", err)
		}
		committed = true
		scheduled = true
		return nil
	}, sqlitex.Options{})
	return queued, scheduled, err
}

type interruptedAttemptRecoveryPlan struct {
	nodeID, requiredRole, agentID, nodeStatus string
	wave                                      int
	trigger                                   string
	sourceAttemptID, sourceNodeRunID          string
	checkpointSourceID                        string
}

func planInterruptedAttemptRecoveryTx(ctx context.Context, tx *sql.Tx, req InterruptedAttemptRecoveryRequest) (interruptedAttemptRecoveryPlan, bool, error) {
	transition := req.Transition
	var plan interruptedAttemptRecoveryPlan
	var nodeClass, attemptState, failureCode, runStatus string
	var latest, continuation, unprojected bool
	err := tx.QueryRowContext(ctx, `SELECT nr.node_id, nr.required_role, nr.agent_id, nr.wave, nr.node_status, wn.node_class,
			ae.state, COALESCE(ae.failure_code, ''), wr.run_status,
			nr.node_run_id = (SELECT latest.node_run_id FROM node_runs latest WHERE latest.run_id = nr.run_id AND latest.node_id = nr.node_id ORDER BY latest.attempt DESC, latest.node_run_id DESC LIMIT 1),
			EXISTS (SELECT 1 FROM node_attempt_recoveries r WHERE r.target_node_run_id = nr.node_run_id AND r.trigger IN (?, ?)),
			nr.node_status IN ('starting', 'running')
			  AND NOT EXISTS (SELECT 1 FROM retry_decisions rd WHERE rd.source_attempt_id = ae.attempt_id AND rd.subject_kind = 'work_order_attempt')
			  AND NOT EXISTS (SELECT 1 FROM node_attempt_recoveries r WHERE r.source_attempt_id = ae.attempt_id AND r.trigger IN (?, ?))
			  AND NOT EXISTS (SELECT 1 FROM attempt_outbox ao WHERE ao.attempt_id = ae.attempt_id AND ao.status = 'pending')
		FROM attempt_executions ae
		JOIN node_runs nr ON nr.node_run_id = ae.node_run_id AND nr.run_id = ae.run_id
		JOIN workflow_runs wr ON wr.run_id = ae.run_id
		JOIN workflow_nodes wn ON wn.workflow_definition_id = wr.workflow_definition_id AND wn.node_id = nr.node_id
		WHERE ae.attempt_id = ? AND ae.run_id = ? AND ae.node_run_id = ? AND ae.execution_mode = 'provider_backed'`,
		RecoveryTriggerRestartResume, RecoveryTriggerRestartRerun, RecoveryTriggerRestartResume, RecoveryTriggerRestartRerun,
		strings.TrimSpace(transition.AttemptID), strings.TrimSpace(transition.RunID), transition.NodeRunID.String).
		Scan(&plan.nodeID, &plan.requiredRole, &plan.agentID, &plan.wave, &plan.nodeStatus, &nodeClass, &attemptState, &failureCode, &runStatus, &latest, &continuation, &unprojected)
	if errors.Is(err, sql.ErrNoRows) {
		return plan, false, nil
	}
	if err != nil {
		return plan, false, fmt.Errorf("load interrupted attempt for recovery: %w", err)
	}
	if attemptState != "committed_failure" || failureCode != ReasonCodeRuntimeInterrupted || runStatus != "running" || !latest || continuation {
		return plan, false, nil
	}
	if req.RequireUnprojected && !unprojected {
		return plan, false, nil
	}
	plan.sourceAttemptID, plan.sourceNodeRunID = strings.TrimSpace(transition.AttemptID), transition.NodeRunID.String
	plan.trigger = RecoveryTriggerRestartRerun
	// Only a delegated execution step publishes the files it changes: it is the
	// one class orchestration runs in the canonical workspace (executionSpecForNode).
	if workflow.ResolveNodeClass(plan.nodeID, nodeClass) != workflow.NodeClassDelegatedExecution {
		return plan, true, nil
	}
	sourceID, resumable, err := restartResumeSourceTx(ctx, tx, transition.RunID, plan.nodeID)
	if err != nil {
		return plan, false, err
	}
	if !resumable {
		// Starting again from the trusted base repeats nothing only when the
		// interrupted attempt changed nothing: no write and no command.
		var changed bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM provider_invocations pi JOIN provider_requests pr ON pr.run_invocation_id = pi.provider_invocation_id
			WHERE pi.attempt_id = ? AND (
			  EXISTS(SELECT 1 FROM provider_native_grants g WHERE g.binding_id = pr.binding_id AND g.tool NOT IN ('read', 'glob', 'grep'))
			  OR EXISTS(SELECT 1 FROM provider_command_calls c WHERE c.binding_id = pr.binding_id)))`, plan.sourceAttemptID).Scan(&changed); err != nil {
			return plan, false, fmt.Errorf("check interrupted attempt effects: %w", err)
		}
		return plan, !changed, nil
	}
	if err := tx.QueryRowContext(ctx, `SELECT node_run_id FROM attempt_executions WHERE attempt_id = ? AND run_id = ?`, sourceID, transition.RunID).Scan(&plan.sourceNodeRunID); err != nil {
		return plan, false, fmt.Errorf("load resume checkpoint lineage: %w", err)
	}
	plan.trigger, plan.sourceAttemptID, plan.checkpointSourceID = RecoveryTriggerRestartResume, sourceID, sourceID
	return plan, true, nil
}

// restartResumeSourceTx returns the checkpoint a restart may resume the step
// from. It applies every check an operator's Resume applies to one step.
func restartResumeSourceTx(ctx context.Context, tx *sql.Tx, runID, nodeID string) (string, bool, error) {
	if reason, err := runResumeConfigurationReasonTx(ctx, tx, runID); err != nil || reason != "" {
		return "", false, err
	}
	sourceID, _, reason, err := resumeStepEligibilityTx(ctx, tx, runID, nodeID)
	if err != nil || reason != "" || sourceID == "" {
		return "", false, err
	}
	consumed, err := resumeCheckpointConsumedTx(ctx, tx, sourceID)
	if err != nil || consumed {
		return "", false, err
	}
	return sourceID, true, nil
}
