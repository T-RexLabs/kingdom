package providerrequest

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"kingdom/internal/core/agenttools"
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

// RunSetupNetworkScope is the network a run's dependency install may use:
// that of the run's building nodes, the nodes of its workflow that do the
// delegated execution, and only what all of them may reach. Like a
// command's, it comes only from the canonical run and its workflow
// definition. A run without such a node, or an authority without a network
// policy, installs offline.
func (a *Authority) RunSetupNetworkScope(ctx context.Context, runID string) (policyguard.NetworkScope, error) {
	if a.commandNetwork == nil {
		return policyguard.NetworkScope{}, nil
	}
	rows, err := a.db.QueryContext(ctx, `SELECT wn.required_role,wn.node_id,wn.node_class
		FROM workflow_runs wr JOIN workflow_nodes wn ON wn.workflow_definition_id=wr.workflow_definition_id
		WHERE wr.run_id=? ORDER BY wn.node_id`, runID)
	if err != nil {
		return policyguard.NetworkScope{}, fmt.Errorf("load the run's building nodes: %w", err)
	}
	defer rows.Close()
	var scope *policyguard.NetworkScope
	for rows.Next() {
		var role, node, class string
		if err := rows.Scan(&role, &node, &class); err != nil {
			return policyguard.NetworkScope{}, err
		}
		resolved := workflow.ResolveNodeClass(node, class)
		if resolved != workflow.NodeClassDelegatedExecution {
			continue
		}
		next := a.commandNetwork.NetworkScope(role, resolved)
		if scope == nil {
			scope = &next
			continue
		}
		scope.AllowedDomains = slices.DeleteFunc(scope.AllowedDomains, func(domain string) bool { return !slices.Contains(next.AllowedDomains, domain) })
	}
	if err := rows.Err(); err != nil || scope == nil {
		return policyguard.NetworkScope{}, err
	}
	return *scope, nil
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

func (a *Authority) CloseAdmission(ctx context.Context, identity providerexecution.RequestIdentity) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		return CloseAdmissionTx(ctx, tx, b.ID, identity, b.Lease, now)
	})
}

// AdmitTool grants one of OpenCode's own tools, which reports its receipt when
// it ends. It returns only after the grant is durable, so Execute=true is never
// observable without the obligation it creates. A tool Kingdom runs goes
// through RunTool or ClaimCommand instead.
func (a *Authority) AdmitTool(ctx context.Context, call ToolCall) (Grant, error) {
	if tool, ok := agenttools.Lookup(call.Tool); !ok || tool.Runner != agenttools.OpenCode {
		return Grant{}, fmt.Errorf("%q is not one of OpenCode's tools", call.Tool)
	}
	var grant Grant
	err := a.transact(ctx, call.Identity, func(b Binding, now time.Time, tx *sql.Tx) (err error) {
		call.BindingID = b.ID
		grant, err = AdmitToolTx(ctx, tx, call, now)
		return err
	})
	return grant, err
}

func (a *Authority) FinishTool(ctx context.Context, identity providerexecution.RequestIdentity, receipt ToolReceipt) error {
	return a.finishTool(ctx, identity, receipt, nil)
}

// finishTool records a receipt for a grant of the identity's request, after
// keep, when given, keeps what the call produced in the same transaction.
func (a *Authority) finishTool(ctx context.Context, identity providerexecution.RequestIdentity, receipt ToolReceipt, keep func(context.Context, *sql.Tx, time.Time) error) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		var owner string
		if err := tx.QueryRowContext(ctx, `SELECT binding_id FROM provider_tool_grants WHERE grant_id=?`, receipt.GrantID).Scan(&owner); err != nil {
			return err
		}
		if owner != b.ID {
			return fmt.Errorf("tool receipt belongs to a different provider request")
		}
		if keep != nil {
			if err := keep(ctx, tx, now); err != nil {
				return err
			}
		}
		return FinishToolTx(ctx, tx, receipt, now)
	})
}

func (a *Authority) ClaimCommand(ctx context.Context, call ToolCall) (CommandClaim, error) {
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
	return a.transact(ctx, identity, func(b Binding, _ time.Time, tx *sql.Tx) error {
		return CheckTerminalTx(ctx, tx, b.ID, b.Lease, terminal)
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
