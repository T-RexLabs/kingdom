package providerrequest

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"time"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/netaccess"
	"kingdom/internal/sqlitex"
)

// Authority commits each provider-side fact in its own canonical transaction.
// Callers name a request by identity; the stored binding supplies its lease, and
// the canonical owner checks inside every helper reject a superseded binding.
type Authority struct {
	db           *sql.DB
	now          func() time.Time
	kingdomPorts []int
}

func NewAuthority(db *sql.DB, now func() time.Time) *Authority {
	if now == nil {
		now = time.Now
	}
	return &Authority{db: db, now: now}
}

// WithKingdomPorts returns an authority whose network policies keep
// commands away from Kingdom's own loopback ports, such as its API's.
func (a *Authority) WithKingdomPorts(ports ...int) *Authority {
	configured := *a
	configured.kingdomPorts = slices.Clone(ports)
	return &configured
}

// RunSetupNetwork is the network a run's dependency install may use: its
// commands', or the package registries when the run is Off, since the
// install is Kingdom's own step. Like a command's, it comes only from the
// canonical run.
func (a *Authority) RunSetupNetwork(ctx context.Context, runID string) (netaccess.Policy, error) {
	policy, err := a.RunNetwork(ctx, runID)
	if err != nil {
		return netaccess.Policy{}, err
	}
	if policy.Level == netaccess.Off {
		policy = netaccess.Policy{Level: netaccess.Limited, KingdomPorts: policy.KingdomPorts}
	}
	return policy, nil
}

// RunNetwork is what a run's agents may reach, as its commands and its
// browser's pages do, read from the canonical run.
func (a *Authority) RunNetwork(ctx context.Context, runID string) (netaccess.Policy, error) {
	return a.networkPolicy(ctx, a.db, a.db.QueryRowContext(ctx, `SELECT internet_access FROM workflow_runs WHERE run_id=?`, runID))
}

// PlanningNetwork is what a planner chat's browser may reach: the session's
// Internet Access and the Allowed Hosts.
func (a *Authority) PlanningNetwork(ctx context.Context, planningSessionID string) (netaccess.Policy, error) {
	return a.networkPolicy(ctx, a.db, a.db.QueryRowContext(ctx, `SELECT internet_access FROM planning_sessions WHERE planning_session_id=?`, planningSessionID))
}

// InternetAccess is the level of the run or planner chat a request works for,
// read from its attempt or planner turn before the invocation exists. It
// decides the shell preflight and whether the request is offered web search.
// Admission still checks the bound owner when a command is claimed.
func (a *Authority) InternetAccess(ctx context.Context, attemptID string) (netaccess.Level, error) {
	var stored string
	err := a.db.QueryRowContext(ctx, `SELECT wr.internet_access FROM attempt_executions ae JOIN workflow_runs wr ON wr.run_id=ae.run_id
		WHERE ae.attempt_id=? AND ae.execution_mode='provider_backed'
		UNION ALL
		SELECT ps.internet_access FROM planning_operations po JOIN planning_sessions ps ON ps.planning_session_id=po.planning_session_id
		WHERE po.operation_id=?`, attemptID, attemptID).Scan(&stored)
	if err != nil {
		return "", fmt.Errorf("load the request's internet access: %w", err)
	}
	return netaccess.ParseLevel(stored)
}

// networkPolicy reads a run's level from row and the Allowed Hosts through q.
// Only the canonical run grants a network; neither a plugin nor the model
// supplies it.
func (a *Authority) networkPolicy(ctx context.Context, q queryer, row *sql.Row) (netaccess.Policy, error) {
	var stored string
	if err := row.Scan(&stored); err != nil {
		return netaccess.Policy{}, fmt.Errorf("load the run's internet access: %w", err)
	}
	level, err := netaccess.ParseLevel(stored)
	if err != nil {
		return netaccess.Policy{}, err
	}
	policy := netaccess.Policy{Level: level, KingdomPorts: slices.Clone(a.kingdomPorts)}
	rows, err := q.QueryContext(ctx, `SELECT host FROM allowed_hosts ORDER BY host`)
	if err != nil {
		return netaccess.Policy{}, fmt.Errorf("load the allowed hosts: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var entry string
		if err := rows.Scan(&entry); err != nil {
			return netaccess.Policy{}, err
		}
		host, err := netaccess.ParseHost(entry)
		if err != nil {
			return netaccess.Policy{}, fmt.Errorf("allowed host %q: %w", entry, err)
		}
		policy.Allowed = append(policy.Allowed, host)
	}
	return policy, rows.Err()
}

type queryer interface {
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

func (a *Authority) transact(ctx context.Context, identity providerexecution.RequestIdentity, body func(Binding, time.Time, *sql.Tx) error) error {
	err := sqlitex.Transaction(ctx, a.db, func(ctx context.Context, tx *sql.Tx) error {
		b, err := ByIdentity(ctx, tx, identity)
		if err != nil {
			return err
		}
		return body(b, a.now(), tx)
	})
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

// FinishTool records a receipt for a grant of the identity's request. keep,
// when given, keeps what a Kingdom-run call produced, such as a screenshot,
// in the same transaction, so it exists exactly when the receipt does; a
// keep that fails leaves neither.
func (a *Authority) FinishTool(ctx context.Context, identity providerexecution.RequestIdentity, receipt ToolReceipt, keep func(context.Context, *sql.Tx, time.Time) error) error {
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
		if err != nil || !claim.Execute {
			return err
		}
		row := tx.QueryRowContext(ctx, `SELECT wr.internet_access FROM provider_invocations pi
			JOIN workflow_runs wr ON wr.run_id=pi.run_id
			WHERE pi.provider_invocation_id=?`, b.Owner.InvocationID)
		claim.Network, err = a.networkPolicy(ctx, tx, row)
		return err
	})
	return claim, err
}

// CompleteCommand records a command's proven end and the hosts it asked
// for, together.
func (a *Authority) CompleteCommand(ctx context.Context, identity providerexecution.RequestIdentity, claimID, digest, guardID string, visits []netaccess.Visit) error {
	return a.transact(ctx, identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		var owner, messageID, callID string
		var completed sql.NullString
		if err := tx.QueryRowContext(ctx, `SELECT binding_id,message_id,call_id,completed_at FROM provider_command_calls WHERE claim_id=?`, claimID).Scan(&owner, &messageID, &callID, &completed); err != nil {
			return err
		}
		if owner != b.ID {
			return fmt.Errorf("command claim belongs to a different provider request")
		}
		if err := CompleteCommandTx(ctx, tx, claimID, digest, guardID, now); err != nil || completed.Valid {
			// A replayed completion keeps the hosts the first one kept.
			return err
		}
		return RecordNetworkTx(ctx, tx, b.ID, messageID, callID, visits)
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
	err := sqlitex.Transaction(ctx, a.db, func(ctx context.Context, tx *sql.Tx) error {
		return RegisterServerInstanceTx(ctx, tx, instance, a.now())
	})
	return err
}

// CloseServerInstance records that a shared server has been proven stopped.
func (a *Authority) CloseServerInstance(ctx context.Context, id string, closure ServerClosure) error {
	err := sqlitex.Transaction(ctx, a.db, func(ctx context.Context, tx *sql.Tx) error {
		return CloseServerInstanceTx(ctx, tx, id, closure, a.now())
	})
	return err
}
