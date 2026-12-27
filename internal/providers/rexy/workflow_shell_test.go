package rexy

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"slices"
	"testing"

	"kingdom/internal/core/workflow"
	"kingdom/internal/execution/guardedshell"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/processguardian"
	"kingdom/internal/providers/provider"
)

type workflowCommandRunnerFunc func(context.Context, guardedshell.ClaimedCommand) (guardedshell.Outcome, error)

func (f workflowCommandRunnerFunc) Run(ctx context.Context, in guardedshell.ClaimedCommand) (guardedshell.Outcome, error) {
	return f(ctx, in)
}

func bindShellWorkflow(t *testing.T, run workflowCommandRunnerFunc) (*sql.DB, *WorkflowExecutor, provider.ExecuteRequest) {
	t.Helper()
	runtimeRoot := t.TempDir()
	return configureBoundWorkflowExecutor(t, "rexy", func(executor *WorkflowExecutor, req *provider.ExecuteRequest) {
		executor.shellRoot = runtimeRoot
		executor.shellRunner = run
		executor.authorizePath = func(_ context.Context, _ provider.ExecuteRequest, tool, path string) error {
			if tool != "shell" || path != "." {
				return ErrWorkflowPathDenied
			}
			return nil
		}
		req.OnCommandGuardianOwnership = func(context.Context, provider.CommandGuardianOwnership) error {
			return errors.New("test runner has no guardian")
		}
		req.OnCommandGuardianQuiescence = func(context.Context, provider.CommandGuardianQuiescence) error {
			return errors.New("test runner has no guardian")
		}
	})
}

func proposeWorkflowShell(ctx context.Context, turn workflowTurn, progress func(string)) (workflowEvent, error) {
	if len(turn.Messages) != 1 {
		return workflowEvent{}, errors.New("command unexpectedly continued the model turn")
	}
	return workflowEvent{
		Kind:       "proposals",
		Invocation: turn.Invocation,
		ID:         "response",
		Calls:      []workflowProposal{{Name: "shell", Arguments: []byte(`{"command":"printf test"}`)}},
	}, nil
}

func TestWorkflowShellNotOfferedOutsideConfiguredRole(t *testing.T) {
	scope := providerrequest.WorkflowDispatchScope{Role: "builder", NodeClass: workflow.NodeClassDelegatedExecution}
	hasShell := func(offers []workflowTool) bool {
		return slices.ContainsFunc(offers, func(tool workflowTool) bool { return tool.Name == "shell" })
	}
	if hasShell(workflowOffers(scope, false)) || !hasShell(workflowOffers(scope, true)) {
		t.Fatal("builder shell catalog does not follow host configuration")
	}
	scope.Role = "architect"
	if hasShell(workflowOffers(scope, true)) {
		t.Fatal("shell escaped the role ceiling")
	}
}

func TestWorkflowShellPolicyDenialCreatesNoClaim(t *testing.T) {
	db, executor, req := bindShellWorkflow(t, func(context.Context, guardedshell.ClaimedCommand) (guardedshell.Outcome, error) {
		t.Fatal("denied command reached the runner")
		return guardedshell.Outcome{}, nil
	})
	executor.modelTurn = proposeWorkflowShell
	executor.authorizePath = func(context.Context, provider.ExecuteRequest, string, string) error {
		return ErrWorkflowPathDenied
	}
	response, err := executor.Execute(t.Context(), req)
	defer response.StreamObservation.ReleaseContent()
	if !errors.Is(err, ErrWorkflowPathDenied) {
		t.Fatalf("execute error = %v", err)
	}
	var count int
	if err := db.QueryRow(`SELECT count(*) FROM provider_command_calls`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("command claim count = %d, error = %v", count, err)
	}
}

func TestWorkflowShellCancelRefusesUnprovedStop(t *testing.T) {
	entered := make(chan guardedshell.ClaimedCommand, 1)
	db, executor, req := bindShellWorkflow(t, func(ctx context.Context, in guardedshell.ClaimedCommand) (guardedshell.Outcome, error) {
		entered <- in
		<-ctx.Done()
		return guardedshell.Outcome{Output: "unsettled"}, ctx.Err()
	})
	executor.modelTurn = proposeWorkflowShell
	executed := make(chan error, 1)
	go func() {
		response, err := executor.Execute(t.Context(), req)
		if response.StreamObservation.Request != nil {
			t.Error("unresolved command produced terminal evidence")
			_ = response.StreamObservation.ReleaseContent()
		}
		executed <- err
	}()
	var in guardedshell.ClaimedCommand
	select {
	case in = <-entered:
	case err := <-executed:
		t.Fatalf("execute returned before starting runner: %v", err)
	case <-t.Context().Done():
		t.Fatal(t.Context().Err())
	}
	t.Cleanup(func() {
		_ = processguardian.ReleaseShellScratch(context.Background(), executor.shellRoot, in.Identity.SessionID)
	})
	var id, line string
	claimErr := db.QueryRow(`SELECT claim_id,json_extract(input_json,'$.command') FROM provider_command_calls`).Scan(&id, &line)
	cancelErr := executor.Cancel(t.Context(), req.AttemptID)
	if claimErr != nil || id != in.Claim.ID || line != in.Line || line != "printf test" {
		t.Fatalf("runner did not receive the exact durable claim: id=%q line=%q error=%v", id, line, claimErr)
	}
	if !errors.Is(cancelErr, providerrequest.ErrResourcesOpen) {
		t.Fatalf("cancel reported no durable debt: %v", cancelErr)
	}
	if err := <-executed; !errors.Is(err, providerrequest.ErrResourcesOpen) {
		t.Fatalf("execute did not report durable debt: %v", err)
	}
	if _, err := os.Stat(in.Scratch); err != nil {
		t.Fatalf("scratch was not retained: %v", err)
	}
}

func TestWorkflowShellKeepsScratchUntilCommandReceiptCloses(t *testing.T) {
	var command guardedshell.ClaimedCommand
	db, executor, req := bindShellWorkflow(t, func(_ context.Context, in guardedshell.ClaimedCommand) (guardedshell.Outcome, error) {
		command = in
		return guardedshell.Outcome{SafeToReleaseTurn: true, Output: "unsettled"}, errors.New("command receipt could not be stored")
	})
	executor.modelTurn = proposeWorkflowShell
	response, err := executor.Execute(t.Context(), req)
	if command.Scratch != "" {
		t.Cleanup(func() {
			_ = processguardian.ReleaseShellScratch(context.Background(), executor.shellRoot, command.Identity.SessionID)
		})
	}
	if response.StreamObservation.ReleaseContent != nil {
		defer response.StreamObservation.ReleaseContent()
	}
	if !errors.Is(err, providerrequest.ErrResourcesOpen) || response.StreamObservation.Request != nil {
		t.Fatalf("execute must withhold terminal evidence while the command receipt is open: %v", err)
	}
	if err := db.QueryRow(`SELECT claim_id FROM provider_command_calls`).Scan(&command.Claim.ID); err != nil {
		t.Fatalf("read durable command claim: %v", err)
	}
	if _, err := os.Stat(command.Scratch); err != nil {
		t.Fatalf("scratch was removed before durable command receipt closure: %v", err)
	}
}
