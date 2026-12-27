package providerrequest

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"kingdom/internal/core/policyguard"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/core/workflow"
	"kingdom/internal/sqlitex"
)

// Authority commits each provider-side fact in its own canonical transaction.
// Callers name a request by identity; the stored binding supplies its lease, and
// the canonical owner checks inside every helper reject a superseded binding.
type Authority struct {
	db             *sql.DB
	now            func() time.Time
	commandNetwork *policyguard.Guard
}

func NewAuthority(db *sql.DB, now func() time.Time) *Authority {
	if now == nil {
		now = time.Now
	}
	return &Authority{db: db, now: now}
}

// WithCommandNetworkPolicy returns an authority that supplies approved
// outbound destinations to newly admitted commands. An authority without a
// network policy grants no outbound destinations.
func (a *Authority) WithCommandNetworkPolicy(guard *policyguard.Guard) *Authority {
	configured := *a
	configured.commandNetwork = guard
	return &configured
}

// CommandRequiresProxy selects the preflight mode from the attempt and its
// workflow definition, before the invocation exists. Admission still checks
// the bound owner in the command claim transaction.
func (a *Authority) CommandRequiresProxy(ctx context.Context, attemptID string) (bool, error) {
	if a.commandNetwork == nil {
		return false, nil
	}
	row := a.db.QueryRowContext(ctx, selectCommandNetworkOwner+` WHERE ae.attempt_id=? AND ae.execution_mode='provider_backed'`, attemptID)
	scope, err := commandNetworkScope(row, a.commandNetwork)
	return len(scope.AllowedDomains) != 0, err
}

func (a *Authority) transact(ctx context.Context, identity providerexecution.RequestIdentity, body func(Binding, time.Time, *sql.Tx) error) error {
	_, err := sqlitex.Transaction(ctx, a.db, func(ctx context.Context, tx *sql.Tx) error {
		b, err := ByIdentity(ctx, tx, identity)
		if err != nil {
			return err
		}
		return body(b, a.now(), tx)
	}, sqlitex.Options{})
	return err
}

func (a *Authority) IssueDispatch(ctx context.Context, identity providerexecution.RequestIdentity) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		return IssueDispatchTx(ctx, tx, b.ID, identity, b.Lease, now)
	})
}

type WorkflowDispatchScope struct {
	Role      string
	NodeClass string
}

// IssueWorkflowDispatch returns the canonical role and node class only after
// dispatch is committed for the exact workflow, invocation and attempt.
func (a *Authority) IssueWorkflowDispatch(ctx context.Context, identity providerexecution.RequestIdentity, attemptID, engine, expectedRole, expectedClass string) (WorkflowDispatchScope, error) {
	var scope WorkflowDispatchScope
	err := a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		if b.Owner.Kind != OwnerRun || b.Owner.InvocationID != identity.RequestID {
			return fmt.Errorf("workflow dispatch requires its canonical run invocation")
		}
		var boundAttempt, boundEngine, nodeID, nodeClass string
		err := tx.QueryRowContext(ctx, `SELECT ae.attempt_id,wr.backend_engine,wn.required_role,wn.node_id,wn.node_class
			FROM provider_invocations pi
			JOIN attempt_executions ae ON ae.attempt_id=pi.attempt_id AND ae.run_id=pi.run_id AND ae.node_run_id=pi.node_run_id
			JOIN node_runs nr ON nr.node_run_id=ae.node_run_id AND nr.run_id=ae.run_id
			JOIN workflow_runs wr ON wr.run_id=nr.run_id
			JOIN workflow_nodes wn ON wn.workflow_definition_id=wr.workflow_definition_id AND wn.node_id=nr.node_id AND wn.required_role=nr.required_role
			WHERE pi.provider_invocation_id=? AND ae.execution_mode='provider_backed'`, b.Owner.InvocationID).
			Scan(&boundAttempt, &boundEngine, &scope.Role, &nodeID, &nodeClass)
		if err != nil {
			return fmt.Errorf("load canonical workflow dispatch scope: %w", err)
		}
		if attemptID != boundAttempt || engine != boundEngine || expectedRole != scope.Role {
			return fmt.Errorf("workflow dispatch does not match its bound attempt, engine, and role")
		}
		scope.NodeClass = workflow.ResolveNodeClass(nodeID, nodeClass)
		if scope.NodeClass != expectedClass {
			return fmt.Errorf("workflow dispatch does not match its prepared node class")
		}
		behavior, err := workflow.BehaviorForNodeContract(scope.NodeClass, scope.Role)
		if err != nil {
			return err
		}
		if behavior.ExecutionOwnership != workflow.NodeExecutionOwnershipProviderBacked {
			return fmt.Errorf("workflow node class %q does not permit provider dispatch", scope.NodeClass)
		}
		return IssueDispatchTx(ctx, tx, b.ID, identity, b.Lease, now)
	})
	if err != nil {
		return WorkflowDispatchScope{}, err
	}
	return scope, nil
}

func (a *Authority) CloseAdmission(ctx context.Context, identity providerexecution.RequestIdentity) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		if err := requireRexyWorkerLease(ctx, tx, b, now); err != nil {
			return err
		}
		return CloseAdmissionTx(ctx, tx, b.ID, identity, b.Lease, now)
	})
}

// AdmitNative returns only after the grant is durable, so Execute=true is never
// observable without the obligation it creates.
func (a *Authority) AdmitNative(ctx context.Context, call NativeCall) (Grant, error) {
	var grant Grant
	err := a.transact(ctx, call.Identity, func(b Binding, now time.Time, tx *sql.Tx) (err error) {
		call.BindingID = b.ID
		grant, err = AdmitNativeTx(ctx, tx, call, now)
		return err
	})
	return grant, err
}

func (a *Authority) FinishNative(ctx context.Context, identity providerexecution.RequestIdentity, receipt NativeReceipt) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		var owner string
		if err := tx.QueryRowContext(ctx, `SELECT binding_id FROM provider_tool_grants WHERE grant_id=?`, receipt.GrantID).Scan(&owner); err != nil {
			return err
		}
		if owner != b.ID {
			return fmt.Errorf("native receipt belongs to a different provider request")
		}
		return FinishNativeTx(ctx, tx, receipt, now)
	})
}

func (a *Authority) ClaimCommand(ctx context.Context, call NativeCall) (CommandClaim, error) {
	var claim CommandClaim
	err := a.transact(ctx, call.Identity, func(b Binding, now time.Time, tx *sql.Tx) (err error) {
		call.BindingID = b.ID
		claim, err = ClaimCommandTx(ctx, tx, call, now)
		if err != nil || !claim.Execute || a.commandNetwork == nil {
			return err
		}
		row := tx.QueryRowContext(ctx, selectCommandNetworkOwner+`
			JOIN provider_invocations pi ON pi.attempt_id=ae.attempt_id AND pi.run_id=ae.run_id AND pi.node_run_id=ae.node_run_id
			WHERE pi.provider_invocation_id=?`, b.Owner.InvocationID)
		claim.Network, err = commandNetworkScope(row, a.commandNetwork)
		return err
	})
	return claim, err
}

func (a *Authority) CompleteCommand(ctx context.Context, identity providerexecution.RequestIdentity, claimID, digest, guardID string) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		var owner string
		if err := tx.QueryRowContext(ctx, `SELECT binding_id FROM provider_command_calls WHERE claim_id=?`, claimID).Scan(&owner); err != nil {
			return err
		}
		if owner != b.ID {
			return fmt.Errorf("command claim belongs to a different provider request")
		}
		return CompleteCommandTx(ctx, tx, claimID, digest, guardID, now)
	})
}

// CheckTerminal refuses a terminal that settlement would refuse. It records
// nothing: the terminal becomes the request's evidence when it settles.
func (a *Authority) CheckTerminal(ctx context.Context, identity providerexecution.RequestIdentity, terminal providerexecution.RequestTerminal) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		if err := requireRexyWorkerLease(ctx, tx, b, now); err != nil {
			return err
		}
		return CheckTerminalTx(ctx, tx, b.ID, b.Lease, terminal)
	})
}

// RequireResourcesClosed checks durable resource closure separately from the
// provider response. A returned worker is not proof of command quiescence.
func (a *Authority) RequireResourcesClosed(ctx context.Context, identity providerexecution.RequestIdentity) error {
	return a.transact(ctx, identity, func(b Binding, _ time.Time, tx *sql.Tx) error {
		return RequireResourcesClosedTx(ctx, tx, b.ID)
	})
}

func (a *Authority) AbortCommand(ctx context.Context, identity providerexecution.RequestIdentity, claimID, digest string) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		var owner string
		if err := tx.QueryRowContext(ctx, `SELECT binding_id FROM provider_command_calls WHERE claim_id=?`, claimID).Scan(&owner); err != nil {
			return err
		}
		if owner != b.ID {
			return fmt.Errorf("command claim belongs to a different provider request")
		}
		return AbortCommandTx(ctx, tx, claimID, digest, now)
	})
}

// Abandon closes an unprovable request once nothing it admitted can still run.
func (a *Authority) Abandon(ctx context.Context, identity providerexecution.RequestIdentity) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		return AbandonTx(ctx, tx, b.ID, b.Lease, now)
	})
}

// RegisterServerInstance records a started shared server. It is the guardian's
// durable launch gate, so the server never runs unrecorded.
func (a *Authority) RegisterServerInstance(ctx context.Context, instance ServerInstance) error {
	_, err := sqlitex.Transaction(ctx, a.db, func(ctx context.Context, tx *sql.Tx) error {
		return RegisterServerInstanceTx(ctx, tx, instance, a.now())
	}, sqlitex.Options{})
	return err
}

// CloseServerInstance records that a shared server has been proven stopped.
func (a *Authority) CloseServerInstance(ctx context.Context, id string, closure ServerClosure) error {
	_, err := sqlitex.Transaction(ctx, a.db, func(ctx context.Context, tx *sql.Tx) error {
		return CloseServerInstanceTx(ctx, tx, id, closure, a.now())
	}, sqlitex.Options{})
	return err
}
