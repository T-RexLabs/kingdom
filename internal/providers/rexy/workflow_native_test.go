package rexy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
)

type nativeAuthorityFixture struct {
	admit  func(providerrequest.NativeCall) (providerrequest.Grant, error)
	finish func(context.Context, providerexecution.RequestIdentity, providerrequest.NativeReceipt) error
}

func (a nativeAuthorityFixture) AdmitNative(_ context.Context, call providerrequest.NativeCall) (providerrequest.Grant, error) {
	return a.admit(call)
}

func (a nativeAuthorityFixture) FinishNative(ctx context.Context, identity providerexecution.RequestIdentity, receipt providerrequest.NativeReceipt) error {
	return a.finish(ctx, identity, receipt)
}

func nativeCallFixture() workflowCall {
	return workflowCall{
		TurnInputSequence: 1,
		Ordinal:           2,
		Proposal:          workflowProposal{Name: "read", Arguments: json.RawMessage(`{"path":"README.md"}`)},
	}
}

func TestWorkflowNativeDoesNotExecuteReplayedGrant(t *testing.T) {
	authority := nativeAuthorityFixture{
		admit: func(providerrequest.NativeCall) (providerrequest.Grant, error) {
			return providerrequest.Grant{ID: "existing", Execute: false}, nil
		},
	}
	run := func(context.Context) (string, bool, error) {
		t.Fatal("replay executed an operation")
		return "", false, nil
	}
	if _, err := runAdmittedNative(t.Context(), authority, providerexecution.RequestIdentity{}, nativeCallFixture(), run); err == nil {
		t.Fatal("replay treated as a completed result")
	}
}

func TestWorkflowNativeWithholdsOutputUntilReceiptIsDurable(t *testing.T) {
	identity := providerexecution.RequestIdentity{RequestID: "bound-request"}
	call := nativeCallFixture()
	settlementErr := errors.New("receipt not durable")
	started := false
	authority := nativeAuthorityFixture{
		admit: func(input providerrequest.NativeCall) (providerrequest.Grant, error) {
			if input.Identity != identity || input.MessageID != "turn-1" || input.CallID != "turn-1-call-2" || input.Tool != "read" || string(input.Input) != string(call.Proposal.Arguments) {
				t.Fatalf("unexpected admitted call: %#v", input)
			}
			return providerrequest.Grant{ID: "grant", Digest: "digest", Execute: true}, nil
		},
		finish: func(_ context.Context, owner providerexecution.RequestIdentity, receipt providerrequest.NativeReceipt) error {
			if !started || owner != identity || receipt.GrantID != "grant" || receipt.Digest != "digest" || receipt.Outcome != "completed" || receipt.Started == nil || !*receipt.Started {
				t.Fatalf("unexpected receipt: %#v", receipt)
			}
			return settlementErr
		},
	}
	run := func(context.Context) (string, bool, error) {
		started = true
		return "private result", true, nil
	}
	result, err := runAdmittedNative(t.Context(), authority, identity, call, run)
	if result != (workflowNativeResult{}) || !errors.Is(err, settlementErr) {
		t.Fatalf("unexpected result: %+v, error: %v", result, err)
	}
}

func TestWorkflowNativeRecordsCancellationAfterGrantAsNotStarted(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	settled := false
	authority := nativeAuthorityFixture{
		admit: func(providerrequest.NativeCall) (providerrequest.Grant, error) {
			cancel()
			return providerrequest.Grant{ID: "grant", Digest: "digest", Execute: true}, nil
		},
		finish: func(ctx context.Context, _ providerexecution.RequestIdentity, receipt providerrequest.NativeReceipt) error {
			if ctx.Err() != nil || receipt.Outcome != "aborted" || receipt.Started == nil || *receipt.Started {
				t.Fatalf("unexpected receipt: %#v, context error: %v", receipt, ctx.Err())
			}
			settled = true
			return nil
		},
	}
	run := func(context.Context) (string, bool, error) {
		t.Fatal("cancelled call started an operation")
		return "", false, nil
	}
	result, err := runAdmittedNative(ctx, authority, providerexecution.RequestIdentity{}, nativeCallFixture(), run)
	if !errors.Is(err, context.Canceled) || !settled {
		t.Fatalf("error = %v, settled = %t", err, settled)
	}
	if result.tool == nil || result.tool.Status != "error" || result.tool.ID != nativeCallFixture().callID() {
		t.Fatalf("aborted grant has no matching tool evidence: %+v", result.tool)
	}
}

func TestWorkflowNativeRecordsStartedEffectAfterLeaseExpiryWithoutSettlingRequest(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	ctx := t.Context()
	prepared, err := executor.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	identity := prepared.Identity
	if _, err := executor.authority.IssueWorkflowDispatch(ctx, identity, req.AttemptID, "rexy", req.Agent, req.WorkspaceAccess.NodeClass()); err != nil {
		t.Fatal(err)
	}

	call := nativeCallFixture()
	call.Proposal = workflowProposal{Name: "edit", Arguments: json.RawMessage(`{"path":"notes.txt"}`)}
	run := func(ctx context.Context) (string, bool, error) {
		var pending int
		err := db.QueryRowContext(ctx, `SELECT count(*) FROM provider_tool_grants WHERE binding_id='binding' AND tool='edit' AND outcome IS NULL`).Scan(&pending)
		if err != nil || pending != 1 {
			t.Fatalf("operation started without its pending grant: count=%d, err=%v", pending, err)
		}
		if _, err := db.ExecContext(ctx, `UPDATE attempt_executions SET lease_expires_at='2026-10-18T09:00:00Z' WHERE attempt_id=?`, req.AttemptID); err != nil {
			t.Fatal(err)
		}
		return "completed after expiry", false, nil
	}
	result, err := runAdmittedNative(ctx, executor.authority, identity, call, run)
	if err != nil || result.tool == nil || result.tool.Status != "completed" {
		t.Fatalf("started operation did not record its receipt: %+v, %v", result, err)
	}
	var outcome string
	var started bool
	err = db.QueryRowContext(ctx, `SELECT outcome,native_started FROM provider_tool_grants WHERE binding_id='binding' AND tool='edit'`).Scan(&outcome, &started)
	if err != nil || outcome != "completed" || !started {
		t.Fatalf("missing durable receipt after expiry: outcome=%q started=%t err=%v", outcome, started, err)
	}
	var drainErr error
	answer := "must not settle"
	response, err := executor.settle(ctx, prepared, workflowEvent{Kind: "reply", Text: &answer}, []providerexecution.RequestTool{*result.tool}, nil, &drainErr, &workflowShellRequest{})
	if response.StreamObservation.Request != nil || err == nil || drainErr == nil || !strings.Contains(err.Error(), "canonical provider lease expired") {
		t.Fatalf("expired worker could settle its request: response=%+v err=%v drain=%v", response.Outcome, err, drainErr)
	}
	binding, err := providerrequest.Get(ctx, db, "binding")
	if err != nil || binding.TerminalReference != nil || binding.AdmissionClosedAt != "" {
		t.Fatalf("expired worker changed admission or terminal state: %+v, %v", binding, err)
	}
}

func TestWorkflowNativeSettlementPreservesCancellationAfterDrain(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	ctx := t.Context()
	prepared, err := executor.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	identity := prepared.Identity
	if _, err := executor.authority.IssueWorkflowDispatch(ctx, identity, req.AttemptID, "rexy", req.Agent, req.WorkspaceAccess.NodeClass()); err != nil {
		t.Fatal(err)
	}
	if err := executor.authority.CloseAdmission(ctx, identity); err != nil {
		t.Fatal(err)
	}
	if err := executor.authority.RequireResourcesClosed(ctx, identity); err != nil {
		t.Fatal(err)
	}

	xctx, cancel := context.WithCancel(ctx)
	cancel()
	var drainErr error
	answer := "must not report success"
	event := workflowEvent{Kind: "reply", ID: "model-reply", Text: &answer}
	response, err := executor.settle(xctx, prepared, event, nil, nil, &drainErr, &workflowShellRequest{})
	obs := response.StreamObservation
	if obs.ReleaseContent != nil {
		t.Cleanup(func() { _ = obs.ReleaseContent() })
	}
	if !errors.Is(err, context.Canceled) || drainErr != nil || response.Outcome.State != "cancelled" || obs.Request == nil || !obs.Cancelled {
		t.Fatalf("cancellation was lost after drain: response=%+v err=%v drain=%v", response.Outcome, err, drainErr)
	}
	binding, err := providerrequest.Get(ctx, db, "binding")
	if err != nil || binding.TerminalReference != nil {
		t.Fatalf("worker recorded a terminal instead of returning evidence: %+v, %v", binding, err)
	}
}

func TestWorkflowNativeTerminalCheckRejectsExpiryAfterAdmissionClosed(t *testing.T) {
	db, executor, req := boundWorkflowExecutor(t, "rexy")
	ctx := t.Context()
	prepared, err := executor.Prepare(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	identity := prepared.Identity
	if _, err := executor.authority.IssueWorkflowDispatch(ctx, identity, req.AttemptID, "rexy", req.Agent, req.WorkspaceAccess.NodeClass()); err != nil {
		t.Fatal(err)
	}
	if err := executor.authority.CloseAdmission(ctx, identity); err != nil {
		t.Fatal(err)
	}

	reply := rexyEvent{Kind: "reply", ID: "model-reply", Text: "terminal answer"}
	response, err := rexyResponse(prepared, reply, nil)
	if err != nil {
		t.Fatal(err)
	}
	obs := response.StreamObservation
	t.Cleanup(func() { _ = obs.ReleaseContent() })
	if err := executor.authority.CheckTerminal(ctx, identity, obs.Request.Terminal); err != nil {
		t.Fatalf("terminal fixture is not valid before expiry: %v", err)
	}
	if _, err := db.ExecContext(ctx, `UPDATE attempt_executions SET lease_expires_at='2026-10-18T09:00:00Z' WHERE attempt_id=?`, req.AttemptID); err != nil {
		t.Fatal(err)
	}
	if err := executor.authority.CheckTerminal(ctx, identity, obs.Request.Terminal); err == nil || !strings.Contains(err.Error(), "canonical provider lease expired") {
		t.Fatalf("expired worker passed terminal validation: %v", err)
	}
}
