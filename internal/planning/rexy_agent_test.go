package planning

import (
	"context"
	"strings"
	"testing"
	"time"

	"kingdom/internal/acp"
	"kingdom/internal/core/providerexecution"
	"kingdom/internal/execution/providerrequest"
	"kingdom/internal/providers/opencode"
	"kingdom/internal/state"
)

func TestRexyPlanningSettlesAndReplaysCanonicalTurns(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	db := stateTestDB(t)
	store := state.NewPlanningStore(db)
	agent := NewRexyAgent(rexyFixtureBinary(t), "fixture-model", providerrequest.NewAuthority(db, nil))
	service := NewService(store, agent, t.TempDir(), func() string { return time.Now().UTC().Format(time.RFC3339Nano) }, deterministicID())
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	session, err := service.CreateSession(ctx, "Rexy fixture", `{"model":"fixture-model"}`)
	if err != nil {
		t.Fatal(err)
	}
	for _, turn := range []struct{ input, reply string }{
		{"First fixture input", "First canonical reply."},
		{"Second fixture input", "Second canonical reply."},
	} {
		created, err := service.CreateOperation(ctx, session.PlanningSessionID, CreateOperationInput{
			Type: state.PlanningOperationTypeReply, ReplySource: state.PlanningTextFromString(turn.input),
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := service.runner.Wait(ctx); err != nil {
			t.Fatal(err)
		}
		op, found, err := store.GetOperation(ctx, created.Operation.OperationID)
		if err != nil || !found || op.Status != state.PlanningOperationStatusSucceeded || op.ResultRef == nil {
			events, _ := store.ListOperationEventsAfterSeqPage(ctx, created.Operation.OperationID, 0, 100)
			t.Fatalf("operation = %#v, err = %v, events = %+v", op, err, events)
		}
		message, err := store.GetMessageInSession(ctx, session.PlanningSessionID, *op.ResultRef)
		if err != nil || message.ContentMarkdown != turn.reply {
			t.Fatalf("message = %#v, err = %v, want %q", message, err, turn.reply)
		}
		if strings.HasPrefix(turn.input, "First") {
			events, err := store.ListOperationEventsAfterSeqPage(ctx, op.OperationID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			var stream strings.Builder
			for _, event := range events {
				if event.EventType == acp.MessagePartEventType {
					stream.WriteString(event.PayloadJSON)
				}
			}
			if !strings.Contains(stream.String(), "First ") || !strings.Contains(stream.String(), "canonical reply.") {
				t.Fatalf("first reply did not publish its streamed text: %s", stream.String())
			}
		}
	}
}

func TestPlanningSessionKeepsBackendAfterReconfiguration(t *testing.T) {
	ctx := context.Background()
	db := stateTestDB(t)
	store := state.NewPlanningStore(db)
	root := t.TempDir()
	now := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	ids := deterministicID()
	rexy := NewService(store, NewRexyAgent("unused", "fixture-model", nil), root, now, ids)
	session, err := rexy.CreateSession(ctx, "Rexy session", `{"model":"fixture-model"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := rexy.Close(ctx); err != nil {
		t.Fatal(err)
	}

	opencode := NewService(store, nil, root, now, ids)
	t.Cleanup(func() { _ = opencode.Close(ctx) })
	defaultSession, err := opencode.CreateSession(ctx, "Default session", `{"model":"fixture-model"}`)
	if err != nil {
		t.Fatal(err)
	}
	if defaultSession.BackendEngine != "opencode" {
		t.Fatalf("default backend = %q, want opencode", defaultSession.BackendEngine)
	}
	readback, found, err := store.GetSession(ctx, session.PlanningSessionID)
	if err != nil || !found || readback.BackendEngine != "rexy" {
		t.Fatalf("persisted backend = %q, found = %v, err = %v", readback.BackendEngine, found, err)
	}
	_, err = opencode.CreateOperation(ctx, session.PlanningSessionID, CreateOperationInput{
		Type: state.PlanningOperationTypeReply, ReplyMarkdown: "Should not be enqueued",
	})
	if err == nil || !strings.Contains(err.Error(), "requires the rexy backend") {
		t.Fatalf("wrong-backend admission error = %v", err)
	}
	readback, found, err = store.GetSession(ctx, session.PlanningSessionID)
	if err != nil || !found || readback.CurrentOperationID != nil {
		t.Fatalf("wrong backend enqueued an operation or lost session: %+v, %v", readback, err)
	}
}

func TestPlanningRecoveryDoesNotDispatchToWrongBackend(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db := stateTestDB(t)
	store := state.NewPlanningStore(db)
	root := t.TempDir()
	now := func() string { return time.Now().UTC().Format(time.RFC3339Nano) }
	ids := deterministicID()
	rexy := NewService(store, NewRexyAgent("unused", "fixture-model", nil), root, now, ids)
	t.Cleanup(func() { _ = rexy.Close(context.Background()) })
	session, err := rexy.CreateSession(ctx, "Rexy session", `{"model":"fixture-model"}`)
	if err != nil {
		t.Fatal(err)
	}
	if err := rexy.Close(ctx); err != nil {
		t.Fatal(err)
	}

	// Seed the durable state left by a stop between enqueue and dispatch.
	const operationID = "po_rexy_queued"
	_, err = store.CreateOperation(ctx, state.CreatePlanningOperationRequest{
		OperationID:        operationID,
		PlanningSessionID:  session.PlanningSessionID,
		Type:               state.PlanningOperationTypeFormalize,
		Status:             state.PlanningOperationStatusQueued,
		RequestPayloadJSON: `{"draft_id":"draft_rexy_queued","draft_created_at":"2026-04-21T17:10:00Z"}`,
		CreatedAt:          now(),
	})
	if err != nil {
		t.Fatal(err)
	}
	processing := state.PlanningSessionConversationStateProcessing
	if err := store.UpdateSession(ctx, state.UpdatePlanningSessionRequest{
		PlanningSessionID:  session.PlanningSessionID,
		ConversationState:  &processing,
		CurrentOperationID: refString(operationID),
		UpdatedAt:          now(),
	}); err != nil {
		t.Fatal(err)
	}

	opencode := NewService(store, &mockAgent{}, root, now, ids)
	t.Cleanup(func() { _ = opencode.Close(context.Background()) })
	if err := opencode.RecoverOperations(ctx); err != nil {
		t.Fatal(err)
	}
	if err := opencode.runner.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	operation, found, err := store.GetOperation(ctx, operationID)
	if err != nil || !found || operation.Status != state.PlanningOperationStatusFailed {
		t.Fatalf("recovered operation = %+v, found = %v, err = %v", operation, found, err)
	}
	if operation.Error == nil || !strings.Contains(*operation.Error, "requires the rexy backend") {
		t.Fatalf("operation did not report a backend mismatch: %+v", operation)
	}
	var invocations int
	err = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM planning_provider_invocations WHERE planning_operation_id = ?`, operationID).Scan(&invocations)
	if err != nil || invocations != 0 {
		t.Fatalf("wrong-backend recovery created %d provider invocations, err = %v", invocations, err)
	}
}

func TestRexyPlanningCancelsAnActiveTurn(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db := stateTestDB(t)
	store := state.NewPlanningStore(db)
	agent := NewRexyAgent(rexyFixtureBinary(t), "fixture-model", providerrequest.NewAuthority(db, nil))
	service := NewService(store, agent, t.TempDir(), func() string { return time.Now().UTC().Format(time.RFC3339Nano) }, deterministicID())
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	session, err := service.CreateSession(ctx, "Rexy cancellation", `{"model":"fixture-model"}`)
	if err != nil {
		t.Fatal(err)
	}
	created, err := service.CreateOperation(ctx, session.PlanningSessionID, CreateOperationInput{
		Type: state.PlanningOperationTypeReply, ReplySource: state.PlanningTextFromString("Fixture waits for cancellation"),
	})
	if err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	waiting := false
	for !waiting {
		select {
		case <-ctx.Done():
			t.Fatal("sidecar did not publish its waiting draft")
		case <-ticker.C:
			events, err := store.ListOperationEventsAfterSeqPage(ctx, created.Operation.OperationID, 0, 100)
			if err != nil {
				t.Fatal(err)
			}
			for _, event := range events {
				if event.EventType == acp.MessagePartEventType && strings.Contains(event.PayloadJSON, "Sidecar waiting") {
					waiting = true
					break
				}
			}
		}
	}
	if _, err := service.CancelOperationByAcpRunID(ctx, created.Operation.AcpRunID, "fixture cancellation"); err != nil {
		t.Fatal(err)
	}
	if err := service.runner.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	stored, found, err := store.GetOperation(ctx, created.Operation.OperationID)
	if err != nil || !found || stored.Status != state.PlanningOperationStatusCancelled || stored.ResultRef != nil {
		t.Fatalf("cancelled operation = %#v, err = %v", stored, err)
	}
}

func TestRexyPrepareRefusesCommandCapability(t *testing.T) {
	executor := rexyExecutor{}
	req := opencode.ExecuteRequest{
		InvocationID: "invocation", AttemptID: "attempt", Agent: "planning-assistant", ForceNewSession: true,
		WorkspacePath: t.TempDir(), OpenPrompt: state.PlanningTextFromString("prompt").Open,
	}
	prepared, err := executor.Prepare(context.Background(), req)
	if err != nil || prepared.Identity.ProfileID != "tool-free" {
		t.Fatalf("profile = %q, err = %v", prepared.Identity.ProfileID, err)
	}
	req.OnCommandGuardianOwnership = func(context.Context, opencode.CommandGuardianOwnership) error {
		return nil
	}
	if _, err := executor.Prepare(context.Background(), req); err == nil {
		t.Fatal("Rexy accepted command capability")
	}
}

func TestRexyInterruptedResponseDoesNotClaimSuccess(t *testing.T) {
	prepared := opencode.Prepared{Identity: providerexecution.RequestIdentity{RequestID: "interrupted"}}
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
