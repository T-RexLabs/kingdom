package rexy

import (
	"context"
	"testing"

	"kingdom/internal/core/providerexecution"
	"kingdom/internal/providers/provider"
	"kingdom/internal/state"
)

func TestRexyPrepareRefusesCommandCapability(t *testing.T) {
	executor := NewPlanner("", "", nil)
	req := provider.ExecuteRequest{
		InvocationID: "invocation", AttemptID: "attempt", Agent: "planning-assistant", ForceNewSession: true,
		WorkspacePath: t.TempDir(), OpenPrompt: state.PlanningTextFromString("prompt").Open,
	}
	prepared, err := executor.Prepare(context.Background(), req)
	if err != nil || prepared.Identity.ProfileID != "tool-free" {
		t.Fatalf("profile = %q, err = %v", prepared.Identity.ProfileID, err)
	}
	req.OnCommandGuardianOwnership = func(context.Context, provider.CommandGuardianOwnership) error {
		return nil
	}
	if _, err := executor.Prepare(context.Background(), req); err == nil {
		t.Fatal("Rexy accepted command capability")
	}
}

func TestRexyInterruptedResponseDoesNotClaimSuccess(t *testing.T) {
	prepared := provider.Prepared{Identity: providerexecution.RequestIdentity{RequestID: "interrupted"}}
	response, err := rexyResponse(prepared, rexyEvent{}, context.Canceled)
	if err != nil {
		t.Fatal(err)
	}
	observation := response.StreamObservation
	t.Cleanup(func() { _ = observation.ReleaseContent() })
	if !observation.Cancelled || observation.Request.Terminal.Outcome != providerexecution.RequestOutcomeInterrupted || observation.CanonicalTerminalTextRef != nil {
		t.Fatalf("cancellation observation = %#v", observation)
	}
}
