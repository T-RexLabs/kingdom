package providerrequest

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"kingdom/internal/core/providerexecution"
)

const rexyWorkflowInstance = "rexy-workflow"

// Worker-side settlement needs a live lease. Exact receipts and Kingdom's
// recovery transactions deliberately do not use this worker fence.
func requireRexyWorkerLease(ctx context.Context, tx *sql.Tx, b Binding, now time.Time) error {
	if b.Owner.Kind != OwnerRun || b.Identity.InstanceID != rexyWorkflowInstance {
		return nil
	}
	owner, err := loadOwner(ctx, tx, b.Owner)
	if err != nil {
		return err
	}
	if err := owner.requireActive(b, false, time.Time{}); err != nil {
		return err
	}
	return owner.requireLeaseFresh(now)
}

// BeginRexyTurn accepts a model response for this request. From this point on
// an older transcript cannot describe the workspace this turn may change.
func (a *Authority) BeginRexyTurn(ctx context.Context, identity providerexecution.RequestIdentity, index int) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		if err := requireRexyTurnAdmission(ctx, tx, b, now); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `INSERT INTO rexy_workflow_boundaries(binding_id,turn_index) VALUES (?,?)
			ON CONFLICT(binding_id) DO UPDATE SET turn_index=excluded.turn_index,transcript=NULL
			WHERE rexy_workflow_boundaries.turn_index+1=excluded.turn_index AND rexy_workflow_boundaries.transcript IS NOT NULL`, b.ID, index)
		return checkRexyBoundaryWrite(result, err)
	})
}

// CompleteRexyTurn publishes the transcript only after the caller has collected
// the whole batch. It cannot revive a superseded or cancelled request.
func (a *Authority) CompleteRexyTurn(ctx context.Context, identity providerexecution.RequestIdentity, index int, transcript []byte) error {
	if len(transcript) == 0 {
		return fmt.Errorf("Rexy transcript is empty")
	}
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		if err := requireRexyTurnAdmission(ctx, tx, b, now); err != nil {
			return err
		}
		var pending bool
		if err := tx.QueryRowContext(ctx, `SELECT
			EXISTS(SELECT 1 FROM provider_tool_grants WHERE binding_id=? AND outcome IS NULL)
			OR EXISTS(SELECT 1 FROM provider_command_calls WHERE binding_id=? AND completed_at IS NULL AND aborted_at IS NULL)`, b.ID, b.ID).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return openResources(OpenUnproven, "Rexy turn has unresolved effects")
		}
		result, err := tx.ExecContext(ctx, `UPDATE rexy_workflow_boundaries SET transcript=?
			WHERE binding_id=? AND turn_index=? AND transcript IS NULL`, transcript, b.ID, index)
		return checkRexyBoundaryWrite(result, err)
	})
}

func requireRexyTurnAdmission(ctx context.Context, tx *sql.Tx, b Binding, now time.Time) error {
	if b.Owner.Kind != OwnerRun || b.Identity.InstanceID != rexyWorkflowInstance {
		return fmt.Errorf("Rexy turn requires a native workflow binding")
	}
	return requireAdmission(ctx, tx, b, now)
}

func checkRexyBoundaryWrite(result sql.Result, err error) error {
	if err != nil {
		return err
	}
	count, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return fmt.Errorf("Rexy turn conflicts with the durable boundary")
	}
	return nil
}

// LoadRexyBoundary reads only a complete turn of a disposed request. If target
// is supplied, the new binding must descend directly from that exact source.
func (a *Authority) LoadRexyBoundary(ctx context.Context, source providerexecution.RequestIdentity, target *providerexecution.RequestIdentity) (int, []byte, error) {
	var index int
	var transcript []byte
	err := a.transact(ctx, source, func(b Binding, _ time.Time, tx *sql.Tx) error {
		if b.Owner.Kind != OwnerRun || b.Identity.InstanceID != rexyWorkflowInstance {
			return fmt.Errorf("Rexy boundary requires a native workflow binding")
		}
		if err := RequireDisposedTx(ctx, tx, b.Owner); err != nil {
			return err
		}
		if target != nil {
			if err := requireRexyResumeEdge(ctx, tx, b, *target); err != nil {
				return err
			}
		}
		return tx.QueryRowContext(ctx, `SELECT turn_index,transcript FROM rexy_workflow_boundaries
			WHERE binding_id=? AND transcript IS NOT NULL`, b.ID).Scan(&index, &transcript)
	})
	return index, transcript, err
}

func requireRexyResumeEdge(ctx context.Context, tx *sql.Tx, source Binding, identity providerexecution.RequestIdentity) error {
	target, err := ByIdentity(ctx, tx, identity)
	if err != nil {
		return err
	}
	if target.Owner.Kind != OwnerRun || identity.InstanceID != rexyWorkflowInstance || identity.SessionID != source.Identity.SessionID || target.LogicalSessionID != source.LogicalSessionID {
		return fmt.Errorf("Rexy resume target belongs to another conversation")
	}
	var selected bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM provider_invocations pi
		JOIN node_attempt_recoveries r ON r.target_node_run_id=pi.node_run_id AND r.run_id=pi.run_id
		JOIN attempt_resume_checkpoints cp ON cp.source_attempt_id=r.checkpoint_source_attempt_id AND cp.source_attempt_id=r.source_attempt_id
		WHERE pi.provider_invocation_id=? AND cp.binding_id=? AND cp.unavailable_reason='')`, target.Owner.InvocationID, source.ID).Scan(&selected)
	if err != nil {
		return err
	}
	if !selected {
		return fmt.Errorf("Rexy resume target did not select this source checkpoint")
	}
	return nil
}
