package providerrequest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"kingdom/internal/core/agenttools"
	"kingdom/internal/core/providerexecution"
)

// OwnerRecord names who a provider request works for: a run's attempt, or a
// planning session.
type OwnerRecord struct {
	Kind OwnerKind
	// RunID, AttemptID and NodeRunID are set for a run's request.
	RunID, AttemptID, NodeRunID string
	// PlanningSessionID is set for a planning session's request.
	PlanningSessionID string
}

// OwnerOf returns the canonical owner of a bound request.
func OwnerOf(ctx context.Context, q Reader, b Binding) (OwnerRecord, error) {
	owner, err := loadOwner(ctx, q, b.Owner)
	if err != nil {
		return OwnerRecord{}, fmt.Errorf("load provider request owner: %w", err)
	}
	if b.Owner.Kind == OwnerRun {
		return OwnerRecord{Kind: OwnerRun, RunID: owner.parent, AttemptID: owner.id, NodeRunID: owner.node}, nil
	}
	return OwnerRecord{Kind: OwnerPlanning, PlanningSessionID: owner.parent}, nil
}

// ToolRun is one admitted call of a tool Kingdom runs inside the transaction
// that admits it.
type ToolRun struct {
	Grant Grant
	Owner OwnerRecord
	// Replay is set when the call was admitted before: the tool reports what
	// it did then and changes nothing.
	Replay bool
	Now    time.Time
}

// RunTool admits a call of a tool Kingdom runs, runs it and records its
// receipt in one transaction, so its grant never waits on a receipt. A run that
// fails leaves none of its writes; its grant is receipted as failed and the
// failure is returned, so settlement still matches the call. Only tools whose
// work is a database change belong here; a command has its own claim and
// guardian.
func (a *Authority) RunTool(ctx context.Context, call ToolCall, run func(context.Context, *sql.Tx, ToolRun) error) error {
	tool, ok := agenttools.Lookup(call.Tool)
	// The shell is run by Kingdom too, but under its guardian, claimed with
	// ClaimCommand.
	if !ok || tool.Runner != agenttools.Kingdom || tool.Name == agenttools.Shell {
		return fmt.Errorf("%q is not a tool Kingdom runs in its admission", call.Tool)
	}
	var failure error
	err := a.transact(ctx, call.Identity, func(b Binding, now time.Time, tx *sql.Tx) error {
		call.BindingID = b.ID
		grant, err := AdmitToolTx(ctx, tx, call, now)
		if err != nil {
			return err
		}
		owner, err := OwnerOf(ctx, tx, b)
		if err != nil {
			return err
		}
		toolRun := ToolRun{Grant: grant, Owner: owner, Replay: !grant.Execute, Now: now}
		if toolRun.Replay {
			return run(ctx, tx, toolRun)
		}
		failure, err = runInSavepoint(ctx, tx, func() error { return run(ctx, tx, toolRun) })
		if err != nil {
			return err
		}
		outcome, started := "completed", true
		if failure != nil {
			outcome = "failed"
		}
		return FinishToolTx(ctx, tx, ToolReceipt{GrantID: grant.ID, Digest: grant.Digest, Outcome: outcome, Started: &started}, now)
	})
	return errors.Join(err, failure)
}

// AdmitKingdomTool admits a call of a tool Kingdom runs outside the
// database, such as a page action in a browser, and returns its grant and its
// owner once the grant is durable. The caller runs the tool only when the
// grant says Execute, never for a replay, and reports how it ended with
// FinishTool. Such a tool changes no workspace, so a grant left without its
// receipt, by a crash during the action, owes nothing. A tool whose work is a
// database change goes through RunTool, and a command through ClaimCommand.
func (a *Authority) AdmitKingdomTool(ctx context.Context, call ToolCall) (Grant, OwnerRecord, error) {
	tool, ok := agenttools.Lookup(call.Tool)
	if !ok || tool.Runner != agenttools.Kingdom || tool.Name == agenttools.Shell || tool.ChangesWorkspace {
		return Grant{}, OwnerRecord{}, fmt.Errorf("%q is not a tool Kingdom runs outside the workspace", call.Tool)
	}
	var grant Grant
	var owner OwnerRecord
	err := a.transact(ctx, call.Identity, func(b Binding, now time.Time, tx *sql.Tx) (err error) {
		call.BindingID = b.ID
		if grant, err = AdmitToolTx(ctx, tx, call, now); err != nil {
			return err
		}
		owner, err = OwnerOf(ctx, tx, b)
		return err
	})
	return grant, owner, err
}

// FinishKingdomTool records how a call admitted with AdmitKingdomTool ended.
// keep, when given, keeps what the call produced, such as a screenshot, in
// the same transaction, so it exists exactly when the receipt does; a keep
// that fails leaves neither.
func (a *Authority) FinishKingdomTool(ctx context.Context, identity providerexecution.RequestIdentity, receipt ToolReceipt, keep func(context.Context, *sql.Tx, time.Time) error) error {
	return a.finishTool(ctx, identity, receipt, keep)
}

// runInSavepoint undoes body's writes when it fails, and returns its failure
// apart from an error of the savepoint itself.
func runInSavepoint(ctx context.Context, tx *sql.Tx, body func() error) (failure, err error) {
	if _, err := tx.ExecContext(ctx, `SAVEPOINT kingdom_tool`); err != nil {
		return nil, err
	}
	if failure = body(); failure != nil {
		if _, err := tx.ExecContext(ctx, `ROLLBACK TO kingdom_tool`); err != nil {
			return failure, err
		}
	}
	_, err = tx.ExecContext(ctx, `RELEASE kingdom_tool`)
	return failure, err
}
